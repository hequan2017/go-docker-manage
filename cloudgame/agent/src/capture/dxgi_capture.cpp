#include "capture/dxgi_capture.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>

extern "C" {
#include <libavutil/pixfmt.h>
#include <libswscale/swscale.h>
}

#include <algorithm>
#include <cstring>
#include <vector>

#include "capture/cursor_compose.h"
#include "util/com_ptr.h"
#include "util/d3d11_context_lock.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

// NV12 纹理环形缓冲：4 张时，帧队列(3) + WebRTC 编码排队很容易在回读前被下一轮
// VideoProcessorBlt 覆盖（P0-3）。扩到 8 张只能降低概率、不能根除，零拷贝路径
// 仍建议联调时用 --no-zero-copy（见 App::CaptureLoop 的运行时告警）。
constexpr size_t kNv12RingSize = 8;

bool IsBgraFormat(DXGI_FORMAT format) {
  return format == DXGI_FORMAT_B8G8R8A8_UNORM || format == DXGI_FORMAT_B8G8R8A8_UNORM_SRGB;
}

const char* FormatName(DXGI_FORMAT format) {
  switch (format) {
    case DXGI_FORMAT_B8G8R8A8_UNORM: return "B8G8R8A8_UNORM";
    case DXGI_FORMAT_B8G8R8A8_UNORM_SRGB: return "B8G8R8A8_UNORM_SRGB";
    case DXGI_FORMAT_R16G16B16A16_FLOAT: return "R16G16B16A16_FLOAT(HDR)";
    case DXGI_FORMAT_R10G10B10A2_UNORM: return "R10G10B10A2_UNORM(10bit)";
    default: return "未知";
  }
}

// AcquireNextFrame 成功后必须配对 ReleaseFrame，用 RAII 保证所有分支都归还
struct FrameReleaser {
  IDXGIOutputDuplication* duplication = nullptr;
  ~FrameReleaser() {
    if (duplication) duplication->ReleaseFrame();
  }
  void Release() {
    if (duplication) {
      duplication->ReleaseFrame();
      duplication = nullptr;
    }
  }
};

}  // namespace

struct DxgiCapture::Impl {
  ComPtr<ID3D11Device> device;
  ComPtr<ID3D11DeviceContext> context;
  ComPtr<IDXGIOutputDuplication> duplication;

  ComPtr<ID3D11Texture2D> staging;
  int staging_width = 0;
  int staging_height = 0;

  SwsContext* sws = nullptr;
  int sws_src_width = 0;
  int sws_src_height = 0;

  // GPU 路径
  ComPtr<ID3D11VideoDevice> video_device;
  ComPtr<ID3D11VideoContext> video_context;
  ComPtr<ID3D11VideoProcessorEnumerator> video_enumerator;
  ComPtr<ID3D11VideoProcessor> video_processor;
  int vp_src_width = 0;
  int vp_src_height = 0;
  ComPtr<ID3D11Texture2D> nv12_ring[kNv12RingSize];
  size_t ring_index = 0;

  int out_width = 0;
  int out_height = 0;
  int fps = 60;
  int src_width = 0;
  int src_height = 0;
  bool gpu = false;
  bool duplicating = false;
  uint32_t seq = 0;
  std::string output_name;

  // 光标合成（仅 CPU 路径）：形状缓冲只在 PointerShapeBufferSize>0 时刷新，
  // 位置/可见性每轮鼠标更新都可能变。GPU 路径不做合成（Init 里打一次 WARN）。
  bool compose_cursor = false;
  std::vector<uint8_t> cursor_shape_buffer;  // GetFramePointerShape 的原始形状数据
  PointerShape cursor_shape;                 // 形状元信息（类型/宽高/pitch）
  size_t cursor_shape_bytes = 0;             // 形状数据有效字节数
  bool cursor_shape_valid = false;
  bool cursor_visible = false;
  int cursor_x = 0;
  int cursor_y = 0;
  bool cursor_warned = false;  // 形状相关 WARN 只打一次，避免每帧刷屏

  void ReleaseResources();
};

namespace {

bool CreateDevice(DxgiCapture::Impl* im, std::string* err) {
  UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
  D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1};
  D3D_FEATURE_LEVEL obtained = D3D_FEATURE_LEVEL_11_0;

  HRESULT hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags, levels,
                                 static_cast<UINT>(sizeof(levels) / sizeof(levels[0])), D3D11_SDK_VERSION,
                                 im->device.Put(), &obtained, im->context.Put());
  if (hr == E_INVALIDARG) {
    // Win7/旧 SDK 不认 11_1，退一步重试
    hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags, levels + 1,
                           static_cast<UINT>(sizeof(levels) / sizeof(levels[0]) - 1), D3D11_SDK_VERSION,
                           im->device.Put(), &obtained, im->context.Put());
  }
  if (FAILED(hr) || !im->device || !im->context) {
    *err = "创建 D3D11 设备失败: " + win::HResultToString(hr) +
           "。请确认安装了 NVIDIA 驱动且会话有可用输出（无头机器需要假负载/虚拟显示器）";
    return false;
  }
  return true;
}

bool CreateDuplication(DxgiCapture::Impl* im, std::string* err) {
  im->duplication.Reset();
  im->duplicating = false;

  ComPtr<IDXGIDevice> dxgi_device;
  HRESULT hr = im->device->QueryInterface(IID_PPV_ARGS(dxgi_device.Put()));
  if (FAILED(hr)) {
    *err = "获取 IDXGIDevice 失败: " + win::HResultToString(hr);
    return false;
  }
  ComPtr<IDXGIAdapter> adapter;
  hr = dxgi_device->GetAdapter(adapter.Put());
  if (FAILED(hr) || !adapter) {
    *err = "获取 DXGI 适配器失败: " + win::HResultToString(hr);
    return false;
  }

  // 逐个输出尝试复制：只有真正在桌面合成的输出才能 DuplicateOutput 成功
  for (UINT index = 0;; ++index) {
    ComPtr<IDXGIOutput> output;
    hr = adapter->EnumOutputs(index, output.Put());
    if (hr == DXGI_ERROR_NOT_FOUND) break;
    if (FAILED(hr)) {
      *err = "枚举显示输出失败（index=" + std::to_string(index) + "）: " + win::HResultToString(hr);
      return false;
    }

    DXGI_OUTPUT_DESC desc{};
    output->GetDesc(&desc);
    const std::string name = win::Utf16ToUtf8(desc.DeviceName);

    ComPtr<IDXGIOutput1> output1;
    hr = output->QueryInterface(IID_PPV_ARGS(output1.Put()));
    if (FAILED(hr)) {
      CG_LOG_WARN("显示输出 %s 不支持 IDXGIOutput1，跳过", name.c_str());
      continue;
    }

    ComPtr<IDXGIOutputDuplication> duplication;
    hr = output1->DuplicateOutput(im->device.Get(), duplication.Put());
    if (FAILED(hr)) {
      CG_LOG_WARN("显示输出 %s 无法复制（0x%08lX），跳过；可能已被其它进程占用或处于特殊桌面",
                  name.c_str(), static_cast<unsigned long>(hr));
      continue;
    }

    im->duplication = std::move(duplication);
    im->duplicating = true;
    im->output_name = name;
    im->src_width = desc.DesktopCoordinates.right - desc.DesktopCoordinates.left;
    im->src_height = desc.DesktopCoordinates.bottom - desc.DesktopCoordinates.top;
    CG_LOG_INFO("采集输出: %s %dx%d (attached=%d)", name.c_str(), im->src_width, im->src_height,
                static_cast<int>(desc.AttachedToDesktop));
    return true;
  }

  *err = "没有可用的桌面输出可复制。请确认已登录交互式会话并连接显示器（或假负载），且没有别的采集程序占用";
  return false;
}

// 刷新光标缓存。必须在 ReleaseFrame 之前调用：GetFramePointerShape 依赖“当前帧仍被持有”。
// - LastMouseUpdateTime == 0：本轮没有鼠标更新，位置/可见性沿用上一轮；
// - PointerShapeBufferSize == 0：只有位置变化，形状沿用缓存；
// - PointerShapeBufferSize > 0：形状变了，重新取形状缓冲 + 形状信息。
void UpdateCursorState(DxgiCapture::Impl* im, const DXGI_OUTDUPL_FRAME_INFO& info) {
  if (info.LastMouseUpdateTime.QuadPart == 0) return;

  // 位置是相对输出（桌面）左上角的左上角坐标，不是热点坐标（DXGI 文档明确）。
  im->cursor_visible = info.PointerPosition.Visible != FALSE;
  im->cursor_x = static_cast<int>(info.PointerPosition.Position.x);
  im->cursor_y = static_cast<int>(info.PointerPosition.Position.y);

  if (info.PointerShapeBufferSize == 0) return;

  if (im->cursor_shape_buffer.size() < info.PointerShapeBufferSize) {
    im->cursor_shape_buffer.resize(info.PointerShapeBufferSize);
  }

  DXGI_OUTDUPL_POINTER_SHAPE_INFO raw{};
  UINT required = 0;
  HRESULT hr = im->duplication->GetFramePointerShape(static_cast<UINT>(im->cursor_shape_buffer.size()),
                                                     im->cursor_shape_buffer.data(), &required, &raw);
  if (hr == DXGI_ERROR_MORE_DATA) {
    // 形状变大（换了大光标）：按返回的 required 扩容后重试一次
    if (required == 0) required = static_cast<UINT>(im->cursor_shape_buffer.size());
    im->cursor_shape_buffer.resize(required);
    hr = im->duplication->GetFramePointerShape(required, im->cursor_shape_buffer.data(), &required, &raw);
  }
  if (FAILED(hr)) {
    // 取不到形状就继续用上一份；ACCESS_LOST 交给下一轮 AcquireNextFrame 统一重建。
    if (!im->cursor_warned) {
      im->cursor_warned = true;
      CG_LOG_WARN("获取光标形状失败（沿用上一份形状）: %s", win::HResultToString(hr).c_str());
    }
    return;
  }

  // 类型白名单：与 DXGI_OUTDUPL_POINTER_SHAPE_TYPE 的数值一致
  const uint32_t type = static_cast<uint32_t>(raw.Type);
  if (type != static_cast<uint32_t>(PointerShapeKind::kMonochrome) &&
      type != static_cast<uint32_t>(PointerShapeKind::kColor) &&
      type != static_cast<uint32_t>(PointerShapeKind::kMaskedColor)) {
    im->cursor_shape_valid = false;
    if (!im->cursor_warned) {
      im->cursor_warned = true;
      CG_LOG_WARN("未知的光标形状类型 %u，跳过光标合成", static_cast<unsigned>(raw.Type));
    }
    return;
  }
  im->cursor_warned = false;

  im->cursor_shape.kind = static_cast<PointerShapeKind>(raw.Type);
  im->cursor_shape.width = static_cast<int>(raw.Width);
  im->cursor_shape.height = static_cast<int>(raw.Height);
  im->cursor_shape.pitch = static_cast<int>(raw.Pitch);
  im->cursor_shape.hotspot_x = static_cast<int>(raw.HotSpot.x);
  im->cursor_shape.hotspot_y = static_cast<int>(raw.HotSpot.y);
  im->cursor_shape_bytes = required > 0 ? static_cast<size_t>(required) : im->cursor_shape_buffer.size();
  im->cursor_shape_valid = true;
}

// GPU 路径：创建/更新 VideoProcessor 与 NV12 纹理环形缓冲
bool EnsureVideoProcessor(DxgiCapture::Impl* im, int src_width, int src_height, std::string* err) {
  if (im->video_processor && im->vp_src_width == src_width && im->vp_src_height == src_height) return true;

  im->video_processor.Reset();
  im->video_enumerator.Reset();
  for (auto& texture : im->nv12_ring) texture.Reset();
  im->ring_index = 0;

  if (!im->video_device) {
    HRESULT hr = im->device->QueryInterface(IID_PPV_ARGS(im->video_device.Put()));
    if (FAILED(hr)) {
      *err = "D3D11 视频设备不可用: " + win::HResultToString(hr);
      return false;
    }
    hr = im->context->QueryInterface(IID_PPV_ARGS(im->video_context.Put()));
    if (FAILED(hr)) {
      *err = "D3D11 视频上下文不可用: " + win::HResultToString(hr);
      return false;
    }
  }

  D3D11_VIDEO_PROCESSOR_CONTENT_DESC content{};
  content.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
  content.InputFrameRate.Numerator = static_cast<UINT>(std::max(1, im->fps));
  content.InputFrameRate.Denominator = 1;
  content.InputWidth = static_cast<UINT>(src_width);
  content.InputHeight = static_cast<UINT>(src_height);
  content.OutputFrameRate = content.InputFrameRate;
  content.OutputWidth = static_cast<UINT>(im->out_width);
  content.OutputHeight = static_cast<UINT>(im->out_height);
  content.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;

  HRESULT hr = im->video_device->CreateVideoProcessorEnumerator(&content, im->video_enumerator.Put());
  if (FAILED(hr)) {
    *err = "创建视频处理器枚举失败: " + win::HResultToString(hr);
    return false;
  }
  hr = im->video_device->CreateVideoProcessor(im->video_enumerator.Get(), 0, im->video_processor.Put());
  if (FAILED(hr)) {
    *err = "创建视频处理器失败: " + win::HResultToString(hr);
    return false;
  }

  // 输入是桌面全范围 RGB，输出是 BT.709 有限范围 NV12（与 player 端解码/渲染约定一致）
  D3D11_VIDEO_PROCESSOR_COLOR_SPACE input_space{};
  input_space.Usage = 0;
  input_space.RGB_Range = 0;  // 0 = full
  input_space.YCbCr_Matrix = 1;  // BT.709
  input_space.YCbCr_xvYCC = 0;
  input_space.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255;
  // 视频上下文的设置调用同样落在 immediate context 上，必须与回读线程互斥。
  {
    std::lock_guard<std::mutex> context_lock(D3d11ImmediateContextMutex());
    im->video_context->VideoProcessorSetStreamColorSpace(im->video_processor.Get(), 0, &input_space);
  }

  D3D11_VIDEO_PROCESSOR_COLOR_SPACE output_space{};
  output_space.Usage = 0;
  output_space.RGB_Range = 0;
  output_space.YCbCr_Matrix = 1;  // BT.709
  output_space.YCbCr_xvYCC = 0;
  output_space.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
  {
    std::lock_guard<std::mutex> context_lock(D3d11ImmediateContextMutex());
    im->video_context->VideoProcessorSetOutputColorSpace(im->video_processor.Get(), &output_space);
  }

  D3D11_TEXTURE2D_DESC desc{};
  desc.Width = static_cast<UINT>(im->out_width);
  desc.Height = static_cast<UINT>(im->out_height);
  desc.MipLevels = 1;
  desc.ArraySize = 1;
  desc.Format = DXGI_FORMAT_NV12;
  desc.SampleDesc.Count = 1;
  desc.Usage = D3D11_USAGE_DEFAULT;
  desc.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
  for (auto& texture : im->nv12_ring) {
    hr = im->device->CreateTexture2D(&desc, nullptr, texture.Put());
    if (FAILED(hr)) {
      *err = "创建 NV12 纹理失败: " + win::HResultToString(hr);
      return false;
    }
  }

  im->vp_src_width = src_width;
  im->vp_src_height = src_height;
  CG_LOG_INFO("全显卡路径就绪：BGRA %dx%d -> NV12 %dx%d (BT.709 limited)", src_width, src_height, im->out_width,
              im->out_height);
  return true;
}

bool ConvertWithVideoProcessor(DxgiCapture::Impl* im, ID3D11Texture2D* src, ID3D11Texture2D* dst,
                               std::string* err) {
  ComPtr<ID3D11VideoProcessorInputView> input_view;
  D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC input_desc{};
  input_desc.FourCC = 0;
  input_desc.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
  input_desc.Texture2D.MipSlice = 0;
  input_desc.Texture2D.ArraySlice = 0;
  HRESULT hr = im->video_device->CreateVideoProcessorInputView(src, im->video_enumerator.Get(), &input_desc,
                                                              input_view.Put());
  if (FAILED(hr)) {
    *err = "创建视频处理器输入视图失败: " + win::HResultToString(hr);
    return false;
  }

  ComPtr<ID3D11VideoProcessorOutputView> output_view;
  D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC output_desc{};
  output_desc.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
  output_desc.Texture2D.MipSlice = 0;
  hr = im->video_device->CreateVideoProcessorOutputView(dst, im->video_enumerator.Get(), &output_desc,
                                                        output_view.Put());
  if (FAILED(hr)) {
    *err = "创建视频处理器输出视图失败: " + win::HResultToString(hr);
    return false;
  }

  D3D11_VIDEO_PROCESSOR_STREAM stream{};
  stream.Enable = TRUE;
  stream.OutputIndex = 0;
  stream.InputFrameOrField = 0;
  stream.PastFrames = 0;
  stream.FutureFrames = 0;
  stream.pInputSurface = input_view.Get();
  // 立即上下文与回读线程（CopyResource/Map）共享：必须持锁提交，避免并发使用同一 context。
  {
    std::lock_guard<std::mutex> context_lock(D3d11ImmediateContextMutex());
    hr = im->video_context->VideoProcessorBlt(im->video_processor.Get(), output_view.Get(), 0, 1, &stream);
  }
  if (FAILED(hr)) {
    *err = "VideoProcessorBlt 失败: " + win::HResultToString(hr);
    return false;
  }
  return true;
}

bool EnsureStaging(DxgiCapture::Impl* im, const D3D11_TEXTURE2D_DESC& src_desc) {
  if (im->staging && im->staging_width == static_cast<int>(src_desc.Width) &&
      im->staging_height == static_cast<int>(src_desc.Height)) {
    return true;
  }
  D3D11_TEXTURE2D_DESC desc{};
  desc.Width = src_desc.Width;
  desc.Height = src_desc.Height;
  desc.MipLevels = 1;
  desc.ArraySize = 1;
  desc.Format = src_desc.Format;
  desc.SampleDesc.Count = 1;
  desc.Usage = D3D11_USAGE_STAGING;
  // 合成光标要写回 staging，需要 READ|WRITE 并配 D3D11_MAP_READ_WRITE；关闭光标时保持只读。
  desc.CPUAccessFlags = im->compose_cursor ? (D3D11_CPU_ACCESS_READ | D3D11_CPU_ACCESS_WRITE)
                                           : D3D11_CPU_ACCESS_READ;
  desc.BindFlags = 0;
  desc.MiscFlags = 0;
  HRESULT hr = im->device->CreateTexture2D(&desc, nullptr, im->staging.Put());
  if (FAILED(hr)) {
    CG_LOG_ERROR("创建 staging 纹理失败: %s", win::HResultToString(hr).c_str());
    return false;
  }
  im->staging_width = static_cast<int>(src_desc.Width);
  im->staging_height = static_cast<int>(desc.Height);
  return true;
}

bool CopyToNv12Cpu(DxgiCapture::Impl* im, ID3D11Texture2D* src, const D3D11_TEXTURE2D_DESC& src_desc,
                   CapturedFrame* frame, std::string* err) {
  if (!EnsureStaging(im, src_desc)) {
    *err = "创建 staging 纹理失败（可能是显存不足）";
    return false;
  }

  // 需要往 staging 上画光标时用 READ_WRITE 映射（staging 在 EnsureStaging 里已带 WRITE 权限）。
  const D3D11_MAP map_type = im->compose_cursor ? D3D11_MAP_READ_WRITE : D3D11_MAP_READ;
  D3D11_MAPPED_SUBRESOURCE mapped{};
  HRESULT hr = E_FAIL;
  for (int attempt = 0; attempt < 3; ++attempt) {
    im->context->CopyResource(im->staging.Get(), src);
    hr = im->context->Map(im->staging.Get(), 0, map_type, 0, &mapped);
    if (SUCCEEDED(hr) && mapped.pData) break;
    if (SUCCEEDED(hr)) {
      im->context->Unmap(im->staging.Get(), 0);
      mapped.pData = nullptr;
    }
    Sleep(1);
  }
  if (!mapped.pData) {
    *err = "映射 staging 纹理失败: " + win::HResultToString(hr);
    return false;
  }

  const int src_width = static_cast<int>(src_desc.Width);
  const int src_height = static_cast<int>(src_desc.Height);

  // 光标合成：Desktop Duplication 的桌面纹理不含硬件光标，必须在回读出来的 BGRA 上、
  // swscale 转 NV12 之前画。形状/位置由 Acquire 里的 UpdateCursorState 维护；
  // 光标不可见或形状还没取到时就跳过。越界（负坐标/伸出屏幕）由合成函数自己裁剪。
  if (im->compose_cursor && im->cursor_visible && im->cursor_shape_valid) {
    ComposeCursorBgra(static_cast<uint8_t*>(mapped.pData), src_width, src_height,
                      static_cast<int>(mapped.RowPitch), im->cursor_shape_buffer.data(), im->cursor_shape_bytes,
                      im->cursor_shape, im->cursor_x, im->cursor_y);
  }

  if (!im->sws || im->sws_src_width != src_width || im->sws_src_height != src_height) {
    im->sws = sws_getCachedContext(im->sws, src_width, src_height, AV_PIX_FMT_BGRA, im->out_width, im->out_height,
                                   AV_PIX_FMT_NV12, SWS_BILINEAR, nullptr, nullptr, nullptr);
    im->sws_src_width = src_width;
    im->sws_src_height = src_height;
    if (!im->sws) {
      im->context->Unmap(im->staging.Get(), 0);
      *err = "创建 swscale 上下文失败";
      return false;
    }
    // 桌面是 full range RGB，编码按 BT.709 limited range 输出
    int* src_coefficients = const_cast<int*>(sws_getCoefficients(SWS_CS_ITU709));
    int* dst_coefficients = const_cast<int*>(sws_getCoefficients(SWS_CS_ITU709));
    sws_setColorspaceDetails(im->sws, src_coefficients, 1, dst_coefficients, 0, 0, 1 << 16, 1 << 16);
  }

  const size_t nv12_size = static_cast<size_t>(im->out_width) * static_cast<size_t>(im->out_height) * 3 / 2;
  if (frame->nv12.size() != nv12_size) frame->nv12.resize(nv12_size);

  const uint8_t* src_data[4] = {static_cast<const uint8_t*>(mapped.pData), nullptr, nullptr, nullptr};
  int src_linesize[4] = {static_cast<int>(mapped.RowPitch), 0, 0, 0};
  uint8_t* dst_data[4] = {frame->nv12.data(), frame->nv12.data() + static_cast<size_t>(im->out_width) * im->out_height,
                          nullptr, nullptr};
  int dst_linesize[4] = {im->out_width, im->out_width, 0, 0};

  sws_scale(im->sws, src_data, src_linesize, 0, src_height, dst_data, dst_linesize);
  im->context->Unmap(im->staging.Get(), 0);

  frame->width = im->out_width;
  frame->height = im->out_height;
  frame->stride = im->out_width;
  return true;
}

}  // namespace

void DxgiCapture::Impl::ReleaseResources() {
  if (sws) {
    sws_freeContext(sws);
    sws = nullptr;
  }
  for (auto& texture : nv12_ring) texture.Reset();
  video_processor.Reset();
  video_enumerator.Reset();
  video_context.Reset();
  video_device.Reset();
  staging.Reset();
  duplication.Reset();
  duplicating = false;
  if (device) {
    // 避免 D3D11 在退出时打印仍被引用的调试警告
    if (context) context->ClearState();
    if (context) context->Flush();
  }
}

DxgiCapture::DxgiCapture() = default;

DxgiCapture::~DxgiCapture() { Shutdown(); }

bool DxgiCapture::Init(int out_width, int out_height, int fps, bool gpu_nv12, bool compose_cursor, std::string* err) {
  Shutdown();
  impl_ = std::make_unique<Impl>();

  if (out_width <= 0 || out_height <= 0 || (out_width % 2) != 0 || (out_height % 2) != 0) {
    *err = "采集目标分辨率必须是正偶数（NV12 要求 2 的倍数），当前 " + std::to_string(out_width) + "x" +
           std::to_string(out_height);
    return false;
  }

  impl_->out_width = out_width;
  impl_->out_height = out_height;
  impl_->fps = fps > 0 ? fps : 60;
  impl_->gpu = gpu_nv12;
  impl_->compose_cursor = compose_cursor;

  if (!CreateDevice(impl_.get(), err)) return false;
  if (!CreateDuplication(impl_.get(), err)) return false;

  if (impl_->gpu) {
    std::string vp_err;
    if (!EnsureVideoProcessor(impl_.get(), impl_->src_width, impl_->src_height, &vp_err)) {
      CG_LOG_WARN("全显卡 NV12 转换不可用（%s），回退到 CPU 颜色转换", vp_err.c_str());
      impl_->gpu = false;
    }
  }

  // 光标合成只在 CPU 路径实现：GPU 零拷贝路径要在 VideoProcessor 前把光标纹理会合进
  // BGRA（需要额外的 cursor 纹理 + 混合），本轮不做。打开合成却走 GPU 路径时每进程只
  // WARN 一次（媒体重建会重复 Init，不该反复刷日志）。
  if (impl_->gpu) {
    if (impl_->compose_cursor) {
      static bool gpu_cursor_warned = false;
      if (!gpu_cursor_warned) {
        gpu_cursor_warned = true;
        CG_LOG_WARN(
            "GPU 零拷贝路径暂不合成光标：桌面/启动器场景看不到鼠标；需要光标请用 --no-zero-copy，"
            "或加 --no-cursor 关闭本条提示");
      }
    }
  } else if (impl_->compose_cursor) {
    CG_LOG_INFO("光标合成已启用（CPU 路径，BGRA 转 NV12 之前绘制）");
  } else {
    CG_LOG_INFO("光标合成已关闭（--no-cursor）：桌面/启动器场景不会显示鼠标");
  }
  return true;
}

void DxgiCapture::Shutdown() {
  if (!impl_) return;
  impl_->ReleaseResources();
  impl_.reset();
}

bool DxgiCapture::Acquire(int timeout_ms, CapturedFrame* frame, std::string* err) {
  if (!impl_ || !frame) {
    if (err) *err = "采集对象未初始化";
    return false;
  }
  Impl& im = *impl_;
  frame->texture = nullptr;

  if (!im.duplication) {
    if (err) *err = "桌面复制未初始化";
    return false;
  }

  const int64_t begin_us = win::NowUs();
  DXGI_OUTDUPL_FRAME_INFO info{};
  ComPtr<IDXGIResource> resource;
  HRESULT hr = im.duplication->AcquireNextFrame(static_cast<UINT>(std::max(0, timeout_ms)), &info, resource.Put());
  if (hr == DXGI_ERROR_WAIT_TIMEOUT) return false;  // 桌面无变化，不算错误

  if (hr == DXGI_ERROR_ACCESS_LOST) {
    CG_LOG_WARN("桌面复制失效（分辨率切换/锁屏/UAC 安全桌面），尝试重建");
    // 重建最多 10 次（锁屏解除后需要时间）
    for (int attempt = 0; attempt < 10; ++attempt) {
      std::string rebuild_err;
      if (CreateDuplication(&im, &rebuild_err)) return false;
      if (attempt == 9 && err) *err = "重建桌面复制失败: " + rebuild_err;
      Sleep(300);
    }
    return false;
  }
  if (FAILED(hr)) {
    if (err) *err = "AcquireNextFrame 失败: " + win::HResultToString(hr);
    return false;
  }

  FrameReleaser releaser{im.duplication.Get()};

  // 光标形状/位置属于“当前帧”的元数据，必须在 ReleaseFrame 之前取（releaser 析构即释放）。
  // 只有鼠标移动、桌面没有新画面时也一样要更新，否则光标会停在旧位置。
  if (im.compose_cursor) UpdateCursorState(&im, info);

  ComPtr<ID3D11Texture2D> texture;
  hr = resource->QueryInterface(IID_PPV_ARGS(texture.Put()));
  if (FAILED(hr) || !texture) {
    if (err) *err = "获取桌面纹理失败: " + win::HResultToString(hr);
    return false;
  }

  D3D11_TEXTURE2D_DESC desc{};
  texture->GetDesc(&desc);
  if (!IsBgraFormat(desc.Format)) {
    if (err) {
      *err = std::string("桌面格式不支持: ") + FormatName(desc.Format) +
             "。请在显示设置关闭 HDR/10bit，或把桌面切成 SDR 8bit";
    }
    return false;
  }

  if (im.gpu) {
    if (!EnsureVideoProcessor(&im, static_cast<int>(desc.Width), static_cast<int>(desc.Height), err)) {
      return false;
    }
    ID3D11Texture2D* target = im.nv12_ring[im.ring_index].Get();
    if (!ConvertWithVideoProcessor(&im, texture.Get(), target, err)) return false;
    // 交给调用方时持有一次引用；环形缓冲按 4 帧轮转（TODO: 接入 NVENC SDK 后改成显存池 + 引用计数）
    target->AddRef();
    frame->texture = target;
    frame->width = im.out_width;
    frame->height = im.out_height;
    frame->stride = im.out_width;
    im.ring_index = (im.ring_index + 1) % kNv12RingSize;
  } else {
    if (!CopyToNv12Cpu(&im, texture.Get(), desc, frame, err)) return false;
  }

  frame->seq = ++im.seq;
  frame->capture_us = win::NowUs() - begin_us;
  return true;
}

int DxgiCapture::src_width() const { return impl_ ? impl_->src_width : 0; }
int DxgiCapture::src_height() const { return impl_ ? impl_->src_height : 0; }
const std::string& DxgiCapture::output_name() const {
  static const std::string kEmpty;
  return impl_ ? impl_->output_name : kEmpty;
}
bool DxgiCapture::gpu_path() const { return impl_ && impl_->gpu; }

}  // namespace cg
