#include "render/d3d11_renderer.h"

#include <d3d11.h>
#include <d3dcompiler.h>
#include <dxgi1_5.h>

#include <algorithm>
#include <cstring>
#include <string>
#include <vector>

#include "util/log.h"
#include "util/text.h"

namespace cg {
namespace {

const char* kShaderSource = R"HLSL(
Texture2D<float>  g_tex_y  : register(t0);
Texture2D<float2> g_tex_uv : register(t1);
SamplerState      g_sampler : register(s0);

struct VSOutput {
  float4 position : SV_POSITION;
  float2 uv : TEXCOORD0;
};

// 全屏三角形：用 SV_VertexID 生成，不需要顶点缓冲。
VSOutput VSMain(uint vertex_id : SV_VertexID) {
  VSOutput output;
  float2 corner = float2((vertex_id << 1) & 2, vertex_id & 2);
  output.position = float4(corner.x * 2.0 - 1.0, 1.0 - corner.y * 2.0, 0.0, 1.0);
  output.uv = corner;
  return output;
}

float4 PSMain(VSOutput input) : SV_TARGET {
  // NV12：Y 为亮度平面，UV 为交错色度平面。
  float y = g_tex_y.Sample(g_sampler, input.uv).r;
  float2 uv = g_tex_uv.Sample(g_sampler, input.uv).rg;

  // BT.709 limited range（Y:16-235, UV:16-240），以 8bit 归一化计算：
  //   Y' = 1.164383 * (Y - 16/255)
  //   R  = Y' + 1.792741 * (V - 0.5)
  //   G  = Y' - 0.213249 * (U - 0.5) - 0.532909 * (V - 0.5)
  //   B  = Y' + 2.112402 * (U - 0.5)
  float luma = 1.164383 * (y - 0.0625);
  float u = uv.x - 0.5;
  float v = uv.y - 0.5;
  float3 rgb;
  rgb.r = luma + 1.792741 * v;
  rgb.g = luma - 0.213249 * u - 0.532909 * v;
  rgb.b = luma + 2.112402 * u;
  return float4(saturate(rgb), 1.0);
}
)HLSL";

// 统一释放 COM 对象；模板避免把具体接口指针强转成 IUnknown**。
template <typename T>
void ReleaseAndNull(T** object) {
  if (*object != nullptr) {
    (*object)->Release();
    *object = nullptr;
  }
}

// 设备重建：连续失败达到上限后不再重试，由 App 提示并退出（避免无限重建死循环）。
constexpr int kMaxDeviceRecoveryAttempts = 2;
// Present 连续失败（非设备丢失错误）上限：达到后按设备失效处理，允许 App 重建或退出。
constexpr int kPresentFailureLimit = 60;

bool IsDeviceLostHresult(HRESULT hr) {
  return hr == DXGI_ERROR_DEVICE_REMOVED || hr == DXGI_ERROR_DEVICE_RESET ||
         hr == DXGI_ERROR_DEVICE_HUNG || hr == DXGI_ERROR_DRIVER_INTERNAL_ERROR;
}

}  // namespace

D3D11Renderer::D3D11Renderer() = default;

D3D11Renderer::~D3D11Renderer() { Shutdown(); }

bool D3D11Renderer::Init(HWND hwnd, int width, int height, std::string* error) {
  hwnd_ = hwnd;
  width_ = std::max(width, 1);
  height_ = std::max(height, 1);
  device_lost_ = false;
  recovery_attempts_ = 0;
  present_failures_ = 0;
  adapter_name_.clear();

  if (!CreateDevice(error)) return false;
  if (!CreateSwapChain(error)) return false;
  if (!CreateBackbufferViews(error)) return false;
  if (!CreatePipeline(error)) return false;

  CG_LOG_INFO("D3D11 渲染器初始化完成：%s（%dx%d，ALLOW_TEARING=%s）", adapter_name_.c_str(),
              width_, height_, tearing_supported_ ? "支持" : "不支持");
  return true;
}

bool D3D11Renderer::CreateDevice(std::string* error) {
  UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;  // Direct2D 叠层需要 BGRA 支持
  const D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0,
                                      D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_10_0};
  D3D_FEATURE_LEVEL obtained = D3D_FEATURE_LEVEL_11_0;

  HRESULT hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags, levels,
                                 static_cast<UINT>(sizeof(levels) / sizeof(levels[0])),
                                 D3D11_SDK_VERSION, &device_,
                                 &obtained, &context_);
  if (FAILED(hr)) {
    // 老系统不支持 11_1 特性级别，去掉重试一次。
    const D3D_FEATURE_LEVEL fallback_levels[] = {D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1,
                                                 D3D_FEATURE_LEVEL_10_0};
    hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags, fallback_levels,
                           static_cast<UINT>(sizeof(fallback_levels) / sizeof(fallback_levels[0])),
                           D3D11_SDK_VERSION, &device_,
                           &obtained, &context_);
  }
  if (FAILED(hr)) {
    if (error != nullptr) *error = "D3D11CreateDevice 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  IDXGIDevice* dxgi_device = nullptr;
  if (SUCCEEDED(device_->QueryInterface(IID_PPV_ARGS(&dxgi_device)))) {
    IDXGIAdapter* adapter = nullptr;
    if (SUCCEEDED(dxgi_device->GetAdapter(&adapter))) {
      DXGI_ADAPTER_DESC description{};
      if (SUCCEEDED(adapter->GetDesc(&description))) {
        adapter_name_ = WideToUtf8(description.Description);
      }
      adapter->Release();
    }
    dxgi_device->Release();
  }
  if (adapter_name_.empty()) adapter_name_ = "未知适配器";
  return true;
}

bool D3D11Renderer::CreateSwapChain(std::string* error) {
  // 重建时按新工厂的能力重新判断，避免沿用上一次的 tearing 结论而带上不支持的标志。
  tearing_supported_ = false;
  IDXGIDevice* dxgi_device = nullptr;
  HRESULT hr = device_->QueryInterface(IID_PPV_ARGS(&dxgi_device));
  if (FAILED(hr)) {
    if (error != nullptr) *error = "获取 IDXGIDevice 失败";
    return false;
  }
  IDXGIAdapter* adapter = nullptr;
  hr = dxgi_device->GetAdapter(&adapter);
  dxgi_device->Release();
  if (FAILED(hr)) {
    if (error != nullptr) *error = "获取 DXGI 适配器失败";
    return false;
  }

  IDXGIFactory2* factory = nullptr;
  hr = adapter->GetParent(IID_PPV_ARGS(&factory));
  adapter->Release();
  if (FAILED(hr)) {
    if (error != nullptr) *error = "获取 IDXGIFactory2 失败";
    return false;
  }

  IDXGIFactory5* factory5 = nullptr;
  if (SUCCEEDED(factory->QueryInterface(IID_PPV_ARGS(&factory5)))) {
    BOOL allow_tearing = FALSE;
    if (SUCCEEDED(factory5->CheckFeatureSupport(DXGI_FEATURE_PRESENT_ALLOW_TEARING, &allow_tearing,
                                                sizeof(allow_tearing)))) {
      tearing_supported_ = allow_tearing != FALSE;
    }
    factory5->Release();
  }

  DXGI_SWAP_CHAIN_DESC1 description{};
  description.Width = static_cast<UINT>(width_);
  description.Height = static_cast<UINT>(height_);
  description.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  description.Stereo = FALSE;
  description.SampleDesc.Count = 1;
  description.SampleDesc.Quality = 0;
  description.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
  description.BufferCount = 2;  // 双缓冲，降低排队延迟
  description.Scaling = DXGI_SCALING_STRETCH;
  description.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD;
  description.AlphaMode = DXGI_ALPHA_MODE_IGNORE;
  description.Flags = tearing_supported_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;

  hr = factory->CreateSwapChainForHwnd(device_, hwnd_, &description, nullptr, nullptr, &swapchain_);
  if (FAILED(hr)) {
    factory->Release();
    if (error != nullptr) *error = "创建 DXGI 交换链失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  // 全屏由 F11 自己的无边框窗口实现，禁用 DXGI 的 Alt+Enter 自动全屏。
  factory->MakeWindowAssociation(hwnd_, DXGI_MWA_NO_ALT_ENTER);
  factory->Release();

  if (swapchain_ == nullptr) {
    if (error != nullptr) *error = "交换链为空";
    return false;
  }
  return true;
}

bool D3D11Renderer::CreateBackbufferViews(std::string* error) {
  ID3D11Texture2D* backbuffer = nullptr;
  HRESULT hr = swapchain_->GetBuffer(0, IID_PPV_ARGS(&backbuffer));
  if (FAILED(hr) || backbuffer == nullptr) {
    if (error != nullptr) *error = "获取交换链后备缓冲失败";
    return false;
  }

  hr = backbuffer->QueryInterface(IID_PPV_ARGS(&backbuffer_surface_));
  if (FAILED(hr)) backbuffer_surface_ = nullptr;  // Direct2D 叠层会降级为不绘制

  D3D11_RENDER_TARGET_VIEW_DESC view_description{};
  view_description.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
  view_description.ViewDimension = D3D11_RTV_DIMENSION_TEXTURE2D;
  view_description.Texture2D.MipSlice = 0;
  hr = device_->CreateRenderTargetView(backbuffer, &view_description, &render_target_);
  backbuffer->Release();
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建后备缓冲 RTV 失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  return true;
}

bool D3D11Renderer::CreatePipeline(std::string* error) {
  UINT compile_flags = D3DCOMPILE_ENABLE_STRICTNESS | D3DCOMPILE_OPTIMIZATION_LEVEL3;
  ID3DBlob* vertex_blob = nullptr;
  ID3DBlob* pixel_blob = nullptr;
  ID3DBlob* errors = nullptr;

  HRESULT hr = D3DCompile(kShaderSource, std::strlen(kShaderSource), "cg-player.hlsl", nullptr,
                          nullptr, "VSMain", "vs_5_0", compile_flags, 0, &vertex_blob, &errors);
  if (FAILED(hr)) {
    std::string message = "编译顶点着色器失败";
    if (errors != nullptr) {
      message += "：";
      message.append(static_cast<const char*>(errors->GetBufferPointer()), errors->GetBufferSize());
      errors->Release();
    }
    if (error != nullptr) *error = message;
    return false;
  }
  if (errors != nullptr) {
    errors->Release();  // 成功时 errors 里可能只有警告
    errors = nullptr;
  }

  hr = D3DCompile(kShaderSource, std::strlen(kShaderSource), "cg-player.hlsl", nullptr, nullptr,
                  "PSMain", "ps_5_0", compile_flags, 0, &pixel_blob, &errors);
  if (FAILED(hr)) {
    std::string message = "编译像素着色器失败";
    if (errors != nullptr) {
      message += "：";
      message.append(static_cast<const char*>(errors->GetBufferPointer()), errors->GetBufferSize());
      errors->Release();
    }
    vertex_blob->Release();
    if (error != nullptr) *error = message;
    return false;
  }
  if (errors != nullptr) {
    errors->Release();
    errors = nullptr;
  }

  hr = device_->CreateVertexShader(vertex_blob->GetBufferPointer(), vertex_blob->GetBufferSize(),
                                   nullptr, &vertex_shader_);
  vertex_blob->Release();
  if (FAILED(hr)) {
    pixel_blob->Release();
    if (error != nullptr) *error = "创建顶点着色器失败";
    return false;
  }

  hr = device_->CreatePixelShader(pixel_blob->GetBufferPointer(), pixel_blob->GetBufferSize(),
                                  nullptr, &pixel_shader_);
  pixel_blob->Release();
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建像素着色器失败";
    return false;
  }

  D3D11_SAMPLER_DESC sampler_description{};
  sampler_description.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
  sampler_description.AddressU = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampler_description.AddressV = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampler_description.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
  sampler_description.MaxLOD = D3D11_FLOAT32_MAX;
  hr = device_->CreateSamplerState(&sampler_description, &sampler_);
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建采样器失败";
    return false;
  }
  return true;
}

bool D3D11Renderer::Resize(int width, int height, std::string* error) {
  width = std::max(width, 1);
  height = std::max(height, 1);
  // 设备已标记丢失：等 App 调 RecoverFromDeviceLost 整体重建，不要在失效设备上反复 Resize。
  if (device_lost_) {
    if (error != nullptr) *error = "D3D11 设备已丢失，等待重建";
    return false;
  }
  if (swapchain_ == nullptr) {
    // 上一次降级/重建已释放交换链：设备仍可用时整体重建，而不是永久黑屏（render_target_ 为空）。
    if (RebuildSwapChain(width, height, error)) return true;
    MarkDeviceLost(0, "交换链已释放且重建失败");
    return false;
  }
  // 尺寸没变但后备缓冲视图缺失（上次 Resize 降级失败）时不能直接返回成功，否则永久黑屏。
  if (render_target_ != nullptr && width == width_ && height == height_) return true;

  if (context_ != nullptr) context_->OMSetRenderTargets(0, nullptr, nullptr);
  ReleaseBackbufferViews();

  const UINT flags = tearing_supported_ ? DXGI_SWAP_CHAIN_FLAG_ALLOW_TEARING : 0;
  HRESULT hr = swapchain_->ResizeBuffers(2, static_cast<UINT>(width), static_cast<UINT>(height),
                                         DXGI_FORMAT_B8G8R8A8_UNORM, flags);
  if (FAILED(hr) && flags != 0) {
    // 降级 1：部分驱动/远程桌面在 ALLOW_TEARING 与当前交换链状态不匹配时拒绝 ResizeBuffers。
    // 去掉 tearing 标志重试，成功后按“不支持 tearing”处理，Present 也不再带该标志。
    hr = swapchain_->ResizeBuffers(2, static_cast<UINT>(width), static_cast<UINT>(height),
                                   DXGI_FORMAT_B8G8R8A8_UNORM, 0);
    if (SUCCEEDED(hr)) {
      tearing_supported_ = false;
      CG_LOG_WARN("ResizeBuffers(ALLOW_TEARING) 失败，关闭 tearing 后重试成功");
    }
  }

  if (SUCCEEDED(hr)) {
    width_ = width;
    height_ = height;
    if (CreateBackbufferViews(error)) {
      present_failures_ = 0;
      return true;
    }
  }

  if (IsDeviceLostHresult(hr)) {
    MarkDeviceLost(static_cast<long>(hr), "ResizeBuffers");
    if (error != nullptr) {
      *error = "ResizeBuffers 失败（设备丢失），HRESULT=" + std::to_string(hr);
    }
    return false;
  }

  // 降级 2：后备缓冲已释放，直接放弃会让 DrawVideo 一直返回 false（黑屏但进程继续跑）。
  // 释放后整体重建交换链；仍失败则标记设备失效，由 App 走“重建或退出”的恢复路径。
  // ResizeBuffers 成功但 RTV 创建失败时 hr 仍是 S_OK，这里统一按“无 HRESULT”记录。
  const long failure_hr = SUCCEEDED(hr) ? 0 : static_cast<long>(hr);
  if (failure_hr != 0) {
    CG_LOG_WARN("ResizeBuffers 失败（HRESULT=0x%08lX），降级为整体重建交换链",
                static_cast<unsigned long>(failure_hr));
  } else {
    CG_LOG_WARN("后备缓冲视图创建失败，降级为整体重建交换链");
  }
  if (RebuildSwapChain(width, height, error)) return true;
  MarkDeviceLost(failure_hr, "重建交换链失败");
  if (error != nullptr) {
    *error = failure_hr != 0 ? ("重建交换链失败，HRESULT=" + std::to_string(failure_hr))
                             : "重建交换链失败";
  }
  return false;
}

bool D3D11Renderer::RebuildSwapChain(int width, int height, std::string* error) {
  if (device_ == nullptr) {
    if (error != nullptr) *error = "D3D11 设备为空，无法重建交换链";
    return false;
  }
  ReleaseBackbufferViews();
  ReleaseAndNull(&swapchain_);
  width_ = std::max(width, 1);
  height_ = std::max(height, 1);
  if (!CreateSwapChain(error)) return false;
  if (!CreateBackbufferViews(error)) {
    ReleaseAndNull(&swapchain_);
    return false;
  }
  present_failures_ = 0;
  return true;
}

bool D3D11Renderer::CreateVideoTextures(int width, int height, std::string* error) {
  ReleaseVideoTextures();

  D3D11_TEXTURE2D_DESC description{};
  description.Width = static_cast<UINT>(width);
  description.Height = static_cast<UINT>(height);
  description.MipLevels = 1;
  description.ArraySize = 1;
  description.Format = DXGI_FORMAT_R8_UNORM;
  description.SampleDesc.Count = 1;
  description.Usage = D3D11_USAGE_DYNAMIC;
  description.BindFlags = D3D11_BIND_SHADER_RESOURCE;
  description.CPUAccessFlags = D3D11_CPU_ACCESS_WRITE;

  HRESULT hr = device_->CreateTexture2D(&description, nullptr, &texture_y_);
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建 Y 平面纹理失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  D3D11_SHADER_RESOURCE_VIEW_DESC view_description{};
  view_description.Format = description.Format;
  view_description.ViewDimension = D3D11_SRV_DIMENSION_TEXTURE2D;
  view_description.Texture2D.MipLevels = 1;
  hr = device_->CreateShaderResourceView(texture_y_, &view_description, &srv_y_);
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建 Y 平面 SRV 失败";
    return false;
  }

  description.Width = static_cast<UINT>(width / 2);
  description.Height = static_cast<UINT>(height / 2);
  description.Format = DXGI_FORMAT_R8G8_UNORM;
  hr = device_->CreateTexture2D(&description, nullptr, &texture_uv_);
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建 UV 平面纹理失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  view_description.Format = description.Format;
  hr = device_->CreateShaderResourceView(texture_uv_, &view_description, &srv_uv_);
  if (FAILED(hr)) {
    if (error != nullptr) *error = "创建 UV 平面 SRV 失败";
    return false;
  }

  video_width_ = width;
  video_height_ = height;
  return true;
}

bool D3D11Renderer::DrawVideo(const uint8_t* nv12, int width, int height, std::string* error) {
  if (context_ == nullptr || swapchain_ == nullptr || render_target_ == nullptr) return false;
  if (nv12 == nullptr || width <= 0 || height <= 0) {
    ClearBlack();
    return true;
  }
  if ((width % 2) != 0 || (height % 2) != 0) {
    if (error != nullptr) *error = "NV12 帧宽高必须为偶数";
    return false;
  }

  if (texture_y_ == nullptr || width != video_width_ || height != video_height_) {
    if (!CreateVideoTextures(width, height, error)) {
      // 创建纹理失败可能是设备已丢失：用 GetDeviceRemovedReason 区分，交给 App 重建/退出。
      if (device_ != nullptr) {
        const HRESULT reason = device_->GetDeviceRemovedReason();
        if (FAILED(reason)) MarkDeviceLost(static_cast<long>(reason), "创建视频纹理");
      }
      return false;
    }
  }

  const size_t y_size = static_cast<size_t>(width) * static_cast<size_t>(height);

  D3D11_MAPPED_SUBRESOURCE mapped{};
  HRESULT hr = context_->Map(texture_y_, 0, D3D11_MAP_WRITE_DISCARD, 0, &mapped);
  if (FAILED(hr)) {
    if (IsDeviceLostHresult(hr)) MarkDeviceLost(static_cast<long>(hr), "Map Y 平面");
    if (error != nullptr) *error = "Map Y 平面纹理失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  for (int row = 0; row < height; ++row) {
    memcpy(static_cast<uint8_t*>(mapped.pData) + static_cast<size_t>(row) * mapped.RowPitch,
           nv12 + static_cast<size_t>(row) * static_cast<size_t>(width),
           static_cast<size_t>(width));
  }
  context_->Unmap(texture_y_, 0);

  hr = context_->Map(texture_uv_, 0, D3D11_MAP_WRITE_DISCARD, 0, &mapped);
  if (FAILED(hr)) {
    if (IsDeviceLostHresult(hr)) MarkDeviceLost(static_cast<long>(hr), "Map UV 平面");
    if (error != nullptr) *error = "Map UV 平面纹理失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  for (int row = 0; row < height / 2; ++row) {
    memcpy(static_cast<uint8_t*>(mapped.pData) + static_cast<size_t>(row) * mapped.RowPitch,
           nv12 + y_size + static_cast<size_t>(row) * static_cast<size_t>(width),
           static_cast<size_t>(width));
  }
  context_->Unmap(texture_uv_, 0);

  const float clear_color[4] = {0.0f, 0.0f, 0.0f, 1.0f};
  context_->OMSetRenderTargets(1, &render_target_, nullptr);
  context_->ClearRenderTargetView(render_target_, clear_color);

  // 保持画面比例（letterbox），避免全屏时拉伸变形。
  D3D11_VIEWPORT viewport{};
  viewport.MinDepth = 0.0f;
  viewport.MaxDepth = 1.0f;
  const float target_width = static_cast<float>(width_);
  const float target_height = static_cast<float>(height_);
  const float source_aspect = static_cast<float>(width) / static_cast<float>(height);
  const float target_aspect = target_width / target_height;
  if (source_aspect > target_aspect) {
    viewport.Width = target_width;
    viewport.Height = target_width / source_aspect;
    viewport.TopLeftX = 0.0f;
    viewport.TopLeftY = (target_height - viewport.Height) * 0.5f;
  } else {
    viewport.Height = target_height;
    viewport.Width = target_height * source_aspect;
    viewport.TopLeftX = (target_width - viewport.Width) * 0.5f;
    viewport.TopLeftY = 0.0f;
  }
  context_->RSSetViewports(1, &viewport);
  context_->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
  context_->VSSetShader(vertex_shader_, nullptr, 0);
  context_->PSSetShader(pixel_shader_, nullptr, 0);
  ID3D11ShaderResourceView* views[2] = {srv_y_, srv_uv_};
  context_->PSSetShaderResources(0, 2, views);
  context_->PSSetSamplers(0, 1, &sampler_);
  context_->Draw(3, 0);

  // 解绑，避免下一帧 Map 与采样资源绑定冲突。
  ID3D11ShaderResourceView* null_views[2] = {nullptr, nullptr};
  context_->PSSetShaderResources(0, 2, null_views);
  return true;
}

void D3D11Renderer::ClearBlack() {
  if (context_ == nullptr || render_target_ == nullptr) return;
  const float clear_color[4] = {0.0f, 0.0f, 0.0f, 1.0f};
  D3D11_VIEWPORT viewport{};
  viewport.Width = static_cast<float>(width_);
  viewport.Height = static_cast<float>(height_);
  viewport.MaxDepth = 1.0f;
  context_->OMSetRenderTargets(1, &render_target_, nullptr);
  context_->RSSetViewports(1, &viewport);
  context_->ClearRenderTargetView(render_target_, clear_color);
}

bool D3D11Renderer::Present() {
  if (swapchain_ == nullptr || device_lost_) return false;
  // 支持 tearing 时用 Present(0, ALLOW_TEARING)；否则 sync interval 0（立即呈现），
  // 由 App 侧的帧节流控制节奏，避免额外一个垂直同步的延迟。
  // 失败只做标记，不在 Present 内部重试/自旋（否则设备丢失后会每帧空转卡住消息循环）：
  // 设备丢失由 App 调 RecoverFromDeviceLost 重建设备/交换链，重建失败则退出。
  const UINT flags = tearing_supported_ ? DXGI_PRESENT_ALLOW_TEARING : 0;
  const HRESULT hr = swapchain_->Present(0, flags);
  if (SUCCEEDED(hr)) {
    present_failures_ = 0;
    return true;
  }

  if (IsDeviceLostHresult(hr)) {
    MarkDeviceLost(static_cast<long>(hr), "Present");
    return false;
  }

  if (++present_failures_ >= kPresentFailureLimit) {
    // 连续失败到上限：按“设备不可用”处理，让 App 重建或退出，而不是一直黑屏空跑。
    MarkDeviceLost(static_cast<long>(hr), "Present 连续失败");
    return false;
  }
  const uint64_t now_ms = GetTickCount64();
  if (now_ms - last_present_log_ms_ >= 1000) {
    last_present_log_ms_ = now_ms;
    CG_LOG_WARN("Present 失败（HRESULT=0x%08lX，连续 %d 次），本帧跳过",
                static_cast<unsigned long>(hr), present_failures_);
  }
  return false;
}

bool D3D11Renderer::RecoverFromDeviceLost(std::string* error) {
  if (hwnd_ == nullptr) {
    if (error != nullptr) *error = "窗口已销毁，无法重建 D3D11 设备";
    return false;
  }
  if (recovery_attempts_ >= kMaxDeviceRecoveryAttempts) {
    if (error != nullptr) {
      *error = "D3D11 设备重建已连续失败 " + std::to_string(recovery_attempts_) + " 次";
    }
    return false;
  }

  ++recovery_attempts_;
  CG_LOG_WARN("D3D11 设备丢失：重建 ID3D11Device 与交换链（第 %d/%d 次）", recovery_attempts_,
              kMaxDeviceRecoveryAttempts);

  ReleaseDeviceResources();
  device_lost_ = false;
  present_failures_ = 0;
  adapter_name_.clear();

  std::string local_error;
  const bool created = CreateDevice(&local_error) && CreateSwapChain(&local_error) &&
                       CreateBackbufferViews(&local_error) && CreatePipeline(&local_error);
  if (!created) {
    device_lost_ = true;
    ReleaseDeviceResources();  // 清掉半初始化的对象，下一次重建从干净状态开始
    if (error != nullptr) *error = "D3D11 设备重建失败：" + local_error;
    CG_LOG_ERROR("D3D11 设备重建失败：%s", local_error.c_str());
    return false;
  }

  recovery_attempts_ = 0;
  CG_LOG_INFO("D3D11 设备已重建：%s（%dx%d，ALLOW_TEARING=%s）", adapter_name_.c_str(), width_,
              height_, tearing_supported_ ? "支持" : "不支持");
  return true;
}

void D3D11Renderer::MarkDeviceLost(long hr, const char* reason) {
  if (device_lost_) return;  // 已经标记过：避免每帧刷同一条日志
  device_lost_ = true;
  const char* text = reason != nullptr ? reason : "未知";
  if (hr != 0) {
    CG_LOG_ERROR(
        "D3D11 设备丢失/交换链失效（%s，HRESULT=0x%08lX）：标记为需要重建，"
        "由 App 重建设备或退出",
        text, static_cast<unsigned long>(hr));
  } else {
    CG_LOG_ERROR(
        "D3D11 渲染设备不可用（%s）：标记为需要重建，由 App 重建设备或退出", text);
  }
}

void D3D11Renderer::ReleaseBackbufferViews() {
  ReleaseAndNull(&render_target_);
  ReleaseAndNull(&backbuffer_surface_);
}

void D3D11Renderer::ReleaseVideoTextures() {
  ReleaseAndNull(&srv_y_);
  ReleaseAndNull(&srv_uv_);
  ReleaseAndNull(&texture_y_);
  ReleaseAndNull(&texture_uv_);
  video_width_ = 0;
  video_height_ = 0;
}

void D3D11Renderer::ReleaseDeviceResources() {
  if (context_ != nullptr) {
    context_->ClearState();
    context_->Flush();
  }
  ReleaseVideoTextures();
  ReleaseBackbufferViews();
  ReleaseAndNull(&sampler_);
  ReleaseAndNull(&pixel_shader_);
  ReleaseAndNull(&vertex_shader_);
  ReleaseAndNull(&swapchain_);
  ReleaseAndNull(&context_);
  ReleaseAndNull(&device_);
}

void D3D11Renderer::Shutdown() {
  ReleaseDeviceResources();
  hwnd_ = nullptr;
  width_ = 1;
  height_ = 1;
  device_lost_ = false;
  recovery_attempts_ = 0;
  present_failures_ = 0;
}

}  // namespace cg
