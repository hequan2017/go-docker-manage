#include "ui/overlay.h"

#include <windows.h>

#include <d2d1.h>
#include <d2d1helper.h>
#include <dwrite.h>

#include <cstdio>
#include <string>
#include <vector>

#include "util/log.h"
#include "util/text.h"

namespace cg {
namespace {

constexpr float kPanelLeft = 16.0f;
constexpr float kPanelTop = 16.0f;
constexpr float kPanelWidth = 460.0f;
constexpr float kLineHeight = 20.0f;
constexpr float kTitleHeight = 24.0f;
constexpr float kTextPadding = 12.0f;

std::wstring Widen(const std::string& text) { return Utf8ToWide(text); }

}  // namespace

Overlay::Overlay() = default;

Overlay::~Overlay() { Shutdown(); }

bool Overlay::Init(std::string* error) {
  HRESULT hr = D2D1CreateFactory(D2D1_FACTORY_TYPE_SINGLE_THREADED, &factory_);
  if (FAILED(hr) || factory_ == nullptr) {
    if (error) *error = "D2D1CreateFactory 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  hr = DWriteCreateFactory(DWRITE_FACTORY_TYPE_SHARED, __uuidof(IDWriteFactory),
                           reinterpret_cast<IUnknown**>(&write_factory_));
  if (FAILED(hr) || write_factory_ == nullptr) {
    if (error) *error = "DWriteCreateFactory 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  hr = write_factory_->CreateTextFormat(L"Microsoft YaHei", nullptr, DWRITE_FONT_WEIGHT_SEMI_BOLD,
                                        DWRITE_FONT_STYLE_NORMAL, DWRITE_FONT_STRETCH_NORMAL, 16.0f,
                                        L"zh-CN", &title_format_);
  if (SUCCEEDED(hr) && title_format_ != nullptr) {
    title_format_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  } else {
    if (error) *error = "创建标题字体失败";
    return false;
  }

  hr = write_factory_->CreateTextFormat(L"Microsoft YaHei", nullptr, DWRITE_FONT_WEIGHT_NORMAL,
                                        DWRITE_FONT_STYLE_NORMAL, DWRITE_FONT_STRETCH_NORMAL, 14.0f,
                                        L"zh-CN", &body_format_);
  if (SUCCEEDED(hr) && body_format_ != nullptr) {
    body_format_->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  } else {
    if (error) *error = "创建正文字体失败";
    return false;
  }
  return true;
}

void Overlay::CreateBrushes() {
  if (target_ == nullptr) return;
  target_->CreateSolidColorBrush(D2D1::ColorF(1.0f, 1.0f, 1.0f, 1.0f), &text_brush_);
  target_->CreateSolidColorBrush(D2D1::ColorF(0.66f, 0.71f, 0.76f, 1.0f), &dim_brush_);
  target_->CreateSolidColorBrush(D2D1::ColorF(0.0f, 0.0f, 0.0f, 0.58f), &panel_brush_);
  target_->CreateSolidColorBrush(D2D1::ColorF(0.36f, 0.92f, 0.62f, 1.0f), &accent_brush_);
}

void Overlay::EnsureTarget(IDXGISurface* surface) {
  if (surface == nullptr) {
    ResetTarget();
    return;
  }
  if (target_ != nullptr && target_surface_ == surface) return;

  ResetTarget();

  const D2D1_RENDER_TARGET_PROPERTIES properties = D2D1::RenderTargetProperties(
      D2D1_RENDER_TARGET_TYPE_DEFAULT,
      D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_IGNORE), 0.0f, 0.0f,
      D2D1_RENDER_TARGET_USAGE_NONE, D2D1_FEATURE_LEVEL_DEFAULT);

  const HRESULT hr = factory_->CreateDxgiSurfaceRenderTarget(surface, &properties, &target_);
  if (FAILED(hr) || target_ == nullptr) {
    // 每帧重试会刷日志，只在第一次失败时告警；画面仍可正常显示，只是没有叠层。
    if (!warned_target_failure_) {
      warned_target_failure_ = true;
      CG_LOG_WARN("创建 Direct2D 表面渲染目标失败（HRESULT=%ld），统计叠层将不可用",
                  static_cast<long>(hr));
    }
    target_ = nullptr;
    return;
  }

  surface->AddRef();
  target_surface_ = surface;
  target_->SetTextAntialiasMode(D2D1_TEXT_ANTIALIAS_MODE_GRAYSCALE);
  target_->SetDpi(96.0f, 96.0f);
  target_->SetTransform(D2D1::Matrix3x2F::Identity());
  CreateBrushes();
}

void Overlay::ResetTarget() {
  if (text_brush_ != nullptr) { text_brush_->Release(); text_brush_ = nullptr; }
  if (dim_brush_ != nullptr) { dim_brush_->Release(); dim_brush_ = nullptr; }
  if (panel_brush_ != nullptr) { panel_brush_->Release(); panel_brush_ = nullptr; }
  if (accent_brush_ != nullptr) { accent_brush_->Release(); accent_brush_ = nullptr; }
  if (target_ != nullptr) { target_->Release(); target_ = nullptr; }
  if (target_surface_ != nullptr) { target_surface_->Release(); target_surface_ = nullptr; }
}

void Overlay::Render(IDXGISurface* surface, int width, int height, const OverlayStats& stats) {
  if (!visible_ || factory_ == nullptr) return;
  (void)width;
  (void)height;

  EnsureTarget(surface);
  if (target_ == nullptr) return;

  std::vector<std::wstring> lines;
  char buffer[512] = {};

  lines.push_back(Widen("状态：" + stats.connection + "    " + stats.transport));

  if (!stats.resolution.empty()) {
    lines.push_back(Widen("分辨率：" + stats.resolution));
  }

  snprintf(buffer, sizeof(buffer), "渲染 %.1f fps    收流 %.1f fps", stats.render_fps,
           stats.recv_fps);
  lines.push_back(Widen(buffer));

  snprintf(buffer, sizeof(buffer), "码率 %.2f Mbps    RTT %.1f ms", stats.bitrate_kbps / 1000.0,
           stats.rtt_ms);
  lines.push_back(Widen(buffer));

  snprintf(buffer, sizeof(buffer), "解码 %.2f ms    抖动 %.1f ms    队列 %.1f ms", stats.decode_ms,
           stats.jitter_ms, stats.queue_ms);
  lines.push_back(Widen(buffer));

  if (stats.agent_capture_ms > 0.0 || stats.agent_encode_ms > 0.0) {
    snprintf(buffer, sizeof(buffer), "agent 采集 %.1f ms    编码 %.1f ms", stats.agent_capture_ms,
             stats.agent_encode_ms);
    lines.push_back(Widen(buffer));
  }

  snprintf(buffer, sizeof(buffer), "丢帧 %llu    丢包 %llu",
           static_cast<unsigned long long>(stats.dropped_frames),
           static_cast<unsigned long long>(stats.lost_packets));
  lines.push_back(Widen(buffer));

  lines.push_back(Widen("解码器：" + stats.decoder));
  lines.push_back(Widen("音频：" + stats.audio));
  lines.push_back(Widen(std::string("F1 隐藏 · F9 鼠标捕获（") +
                        (stats.mouse_captured ? "开" : "关") +
                        "） · F11 全屏 · Ctrl+Shift+Q 退出"));

  const float panel_height = kTextPadding * 2.0f + kTitleHeight + kLineHeight * static_cast<float>(lines.size());
  const D2D1_ROUNDED_RECT panel =
      D2D1::RoundedRect(D2D1::RectF(kPanelLeft, kPanelTop, kPanelLeft + kPanelWidth,
                                    kPanelTop + panel_height),
                        6.0f, 6.0f);

  target_->BeginDraw();
  target_->SetTransform(D2D1::Matrix3x2F::Identity());
  if (panel_brush_ != nullptr) target_->FillRoundedRectangle(panel, panel_brush_);

  const std::wstring title = Widen("cg-player · " + stats.session);
  const D2D1_RECT_F title_rect =
      D2D1::RectF(kPanelLeft + kTextPadding, kPanelTop + kTextPadding,
                  kPanelLeft + kPanelWidth - kTextPadding,
                  kPanelTop + kTextPadding + kTitleHeight);
  if (title_format_ != nullptr && accent_brush_ != nullptr) {
    target_->DrawTextW(title.c_str(), static_cast<UINT32>(title.size()), title_format_, title_rect,
                       accent_brush_);
  }

  float line_top = kPanelTop + kTextPadding + kTitleHeight;
  for (size_t index = 0; index < lines.size(); ++index) {
    const D2D1_RECT_F rect =
        D2D1::RectF(kPanelLeft + kTextPadding, line_top,
                    kPanelLeft + kPanelWidth - kTextPadding, line_top + kLineHeight);
    ID2D1SolidColorBrush* brush = (index + 1 == lines.size() && dim_brush_ != nullptr) ? dim_brush_ : text_brush_;
    if (body_format_ != nullptr && brush != nullptr) {
      target_->DrawTextW(lines[index].c_str(), static_cast<UINT32>(lines[index].size()), body_format_,
                         rect, brush);
    }
    line_top += kLineHeight;
  }

  const HRESULT hr = target_->EndDraw();
  if (hr == D2DERR_RECREATE_TARGET) {
    ResetTarget();
  }
}

void Overlay::Shutdown() {
  ResetTarget();
  if (title_format_ != nullptr) { title_format_->Release(); title_format_ = nullptr; }
  if (body_format_ != nullptr) { body_format_->Release(); body_format_ = nullptr; }
  if (write_factory_ != nullptr) { write_factory_->Release(); write_factory_ = nullptr; }
  if (factory_ != nullptr) { factory_->Release(); factory_ = nullptr; }
}

}  // namespace cg
