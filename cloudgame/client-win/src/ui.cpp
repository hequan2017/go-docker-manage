#include "ui.h"

#include "quality.h"

#include <algorithm>
#include <cmath>
#include <cstddef>

namespace cg {
namespace {

// ---- 主题 ----
constexpr D2D1_COLOR_F Rgb(unsigned int hex, float alpha = 1.0f) {
  return D2D1_COLOR_F{static_cast<float>((hex >> 16) & 0xFF) / 255.0f,
                      static_cast<float>((hex >> 8) & 0xFF) / 255.0f,
                      static_cast<float>(hex & 0xFF) / 255.0f, alpha};
}

const D2D1_COLOR_F kBgTop = Rgb(0x0B0E14);
const D2D1_COLOR_F kBgBottom = Rgb(0x111722);
const D2D1_COLOR_F kPanel = Rgb(0x171C26);
const D2D1_COLOR_F kPanel2 = Rgb(0x1E2533);
const D2D1_COLOR_F kPanelHover = Rgb(0x273044);
const D2D1_COLOR_F kInputBg = Rgb(0x11151D);
const D2D1_COLOR_F kBorder = Rgb(0x2A3242);
const D2D1_COLOR_F kAccent = Rgb(0x3D7BFF);
const D2D1_COLOR_F kAccentLight = Rgb(0x5C93FF);
const D2D1_COLOR_F kAccent2 = Rgb(0x8B5CF6);
const D2D1_COLOR_F kText = Rgb(0xE8ECF4);
const D2D1_COLOR_F kMuted = Rgb(0x8B95A8);
const D2D1_COLOR_F kFaint = Rgb(0x5A6478);
const D2D1_COLOR_F kDanger = Rgb(0xF87171);
const D2D1_COLOR_F kSuccess = Rgb(0x3DDC97);
const D2D1_COLOR_F kWarn = Rgb(0xFBBF24);
const D2D1_COLOR_F kTopBg = Rgb(0x10141C);

constexpr float kTopBarH = 64.0f;
constexpr float kPagePad = 28.0f;
constexpr float kCardH = 214.0f;
constexpr float kCardGap = 20.0f;
constexpr float kCardRadius = 14.0f;
constexpr float kInputPadX = 14.0f;
constexpr float kRowH = 60.0f;
constexpr float kWalletRowH = 44.0f;

D2D1_RECT_F RectF(float l, float t, float r, float b) {
  return D2D1_RECT_F{l, t, r, b};
}

D2D1_RECT_F Inflate(const D2D1_RECT_F& r, float d) {
  return RectF(r.left - d, r.top - d, r.right + d, r.bottom + d);
}

D2D1_RECT_F Intersect(const D2D1_RECT_F& a, const D2D1_RECT_F& b) {
  return RectF(std::max(a.left, b.left), std::max(a.top, b.top), std::min(a.right, b.right),
               std::min(a.bottom, b.bottom));
}

bool IsVisibleRect(const D2D1_RECT_F& r) {
  return r.right > r.left && r.bottom > r.top;
}

bool Contains(const D2D1_RECT_F& r, float x, float y) {
  return x >= r.left && x <= r.right && y >= r.top && y <= r.bottom;
}

std::string IdForGame(long long id) {
  return "btn:game:" + std::to_string(id);
}

std::string IdForStop(long long id) {
  return "btn:stop:" + std::to_string(id);
}

std::string IdForResume(long long id) {
  return "btn:resume:" + std::to_string(id);
}

bool MatchesFilter(const UiModel& model, const GameCard& game) {
  if (model.activeCategory.empty() || model.activeCategory == L"全部") return true;
  return game.category == model.activeCategory;
}

std::wstring CategoryLabel(const std::wstring& category) {
  if (category == L"moba") return L"MOBA";
  if (category == L"fps") return L"FPS";
  if (category == L"rpg") return L"RPG";
  if (category == L"racing") return L"竞速";
  if (category == L"sports") return L"体育";
  if (category == L"casual") return L"休闲";
  if (category.empty()) return L"其它";
  return category;
}

std::wstring StatusLabel(const std::wstring& status) {
  if (status == L"creating") return L"创建中";
  if (status == L"running") return L"运行中";
  if (status == L"closing") return L"结束中";
  if (status == L"closed") return L"已结束";
  if (status == L"failed") return L"异常";
  if (status == L"arrears") return L"欠费";
  if (status.empty()) return L"未知";
  return status;
}

// 钱包流水类型统一转中文，未知类型原样展示，避免服务端新增类型时显示空白。
std::wstring TxTypeLabel(const std::wstring& type) {
  if (type == L"recharge") return L"充值";
  if (type == L"consume") return L"消费";
  if (type == L"bonus") return L"赠送";
  if (type == L"adjust") return L"调账";
  if (type.empty()) return L"其它";
  return type;
}

// 入账显示 +¥x.xx，扣费沿用 FormatMoneyW 的负号。
std::wstring TxAmountText(long long cents) {
  if (cents > 0) return L"+" + FormatMoneyW(static_cast<int64_t>(cents));
  return FormatMoneyW(static_cast<int64_t>(cents));
}

bool CanStop(const std::wstring& status) {
  // closing 由服务端收尾，客户端不再重复提交。
  return status == L"running" || status == L"creating" || status == L"arrears";
}

std::wstring FirstChar(const std::wstring& text) {
  if (text.empty()) return L"?";
  size_t count = 1;
  if (text.size() >= 2 && text[0] >= 0xD800 && text[0] <= 0xDBFF) count = 2;
  return text.substr(0, count);
}

struct Palette {
  unsigned int from;
  unsigned int to;
};

Palette PaletteFor(long long id) {
  static const Palette kPalettes[6] = {
      {0x1F4E79, 0x2E8BC0}, {0x3B2E7E, 0x8E54E9}, {0x1D4350, 0x4FB286},
      {0x5A2A42, 0xB4437A}, {0x33422B, 0x7BA05B}, {0x4A3419, 0xC08B45},
  };
  unsigned long long v = static_cast<unsigned long long>(id < 0 ? -id : id);
  v ^= v >> 7;
  return kPalettes[static_cast<size_t>(v % 6)];
}

struct SessionColumns {
  float no;
  float game;
  float status;
  float quality;
  float duration;
  float cost;
  float action;
  float actionRight;
};

SessionColumns ComputeColumns(const D2D1_RECT_F& view) {
  SessionColumns c{};
  c.no = view.left + 20.0f;
  c.actionRight = view.right - 18.0f;
  // 操作列放“继续 + 结束”两个按钮（2×58 + 8 间距 + 内边距），比只放“结束”宽 64。
  c.action = c.actionRight - 144.0f;
  c.cost = c.action - 12.0f - 110.0f;
  c.duration = c.cost - 96.0f;
  c.quality = c.duration - 100.0f;
  c.status = c.quality - 96.0f;
  c.game = c.no + 190.0f;
  return c;
}

struct WalletColumns {
  float type;
  float amount;
  float balance;
  float remark;
  float remarkRight;
  float time;
  float timeRight;
};

WalletColumns ComputeWalletColumns(const D2D1_RECT_F& list) {
  WalletColumns c{};
  c.type = list.left + 14.0f;
  c.timeRight = list.right - 12.0f;
  c.time = c.timeRight - 148.0f;
  c.balance = c.time - 12.0f - 108.0f;
  c.amount = c.balance - 12.0f - 118.0f;
  c.remark = c.type + 78.0f;
  c.remarkRight = c.amount - 12.0f;
  return c;
}

struct StatusStyle {
  std::wstring label;
  D2D1_COLOR_F fg;
  D2D1_COLOR_F bg;
};

StatusStyle StyleForStatus(const std::wstring& status) {
  StatusStyle s;
  s.label = StatusLabel(status);
  if (status == L"running") {
    s.fg = kSuccess;
    s.bg = Rgb(0x3DDC97, 0.13f);
  } else if (status == L"creating") {
    s.fg = kWarn;
    s.bg = Rgb(0xFBBF24, 0.13f);
  } else if (status == L"arrears" || status == L"failed") {
    s.fg = kDanger;
    s.bg = Rgb(0xF87171, 0.13f);
  } else {
    s.fg = kMuted;
    s.bg = Rgb(0x8B95A8, 0.12f);
  }
  return s;
}

bool CreateFormat(IDWriteFactory* factory, DWRITE_FONT_WEIGHT weight, float size,
                  IDWriteTextFormat** out) {
  HRESULT hr = factory->CreateTextFormat(L"Microsoft YaHei UI", nullptr, weight,
                                         DWRITE_FONT_STYLE_NORMAL, DWRITE_FONT_STRETCH_NORMAL,
                                         size, L"zh-cn", out);
  if (FAILED(hr)) return false;
  (*out)->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  return true;
}

}  // namespace

// ---------------- EditState ----------------

void EditState::Insert(wchar_t ch) {
  if (text.size() >= maxLen) return;
  if (caret > text.size()) caret = text.size();
  text.insert(text.begin() + static_cast<std::ptrdiff_t>(caret), ch);
  ++caret;
}

void EditState::Backspace() {
  if (caret == 0 || text.empty()) return;
  if (caret > text.size()) caret = text.size();
  text.erase(caret - 1, 1);
  --caret;
}

void EditState::DeleteForward() {
  if (caret >= text.size()) return;
  text.erase(caret, 1);
}

void EditState::MoveLeft(bool word) {
  if (caret == 0) return;
  --caret;
  if (word) {
    while (caret > 0 && text[caret - 1] == L' ') --caret;
    while (caret > 0 && text[caret - 1] != L' ') --caret;
  }
}

void EditState::MoveRight(bool word) {
  if (caret >= text.size()) return;
  ++caret;
  if (word) {
    while (caret < text.size() && text[caret] != L' ') ++caret;
    while (caret < text.size() && text[caret] == L' ') ++caret;
  }
}

void EditState::Home() {
  caret = 0;
}

void EditState::End() {
  caret = text.size();
}

void EditState::SetText(const std::wstring& value) {
  text = value;
  caret = text.size();
}

// ---------------- 生命周期 ----------------

Ui::Ui() = default;
Ui::~Ui() = default;

bool Ui::Init(HWND hwnd) {
  hwnd_ = hwnd;
  if (FAILED(D2D1CreateFactory(D2D1_FACTORY_TYPE_SINGLE_THREADED, d2d_.GetAddressOf()))) {
    return false;
  }
  if (FAILED(DWriteCreateFactory(DWRITE_FACTORY_TYPE_SHARED, __uuidof(IDWriteFactory),
                                 reinterpret_cast<IUnknown**>(dwrite_.GetAddressOf())))) {
    return false;
  }
  return CreateFormats();
}

void Ui::Shutdown() {
  ReleaseTarget();
  ellipsis_.clear();
  fTitle_.Reset();
  fH2_.Reset();
  fBody_.Reset();
  fBodyBold_.Reset();
  fSmall_.Reset();
  fTiny_.Reset();
  fCardName_.Reset();
  fHero_.Reset();
  dwrite_.Reset();
  d2d_.Reset();
  hwnd_ = nullptr;
}

bool Ui::CreateFormats() {
  if (!dwrite_) return false;
  bool ok = CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_SEMI_BOLD, 26.0f,
                         fTitle_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_SEMI_BOLD, 18.0f,
                         fH2_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_NORMAL, 14.0f, fBody_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_SEMI_BOLD, 14.0f,
                         fBodyBold_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_NORMAL, 12.0f, fSmall_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_NORMAL, 11.0f, fTiny_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_SEMI_BOLD, 16.0f,
                         fCardName_.GetAddressOf()) &&
            CreateFormat(dwrite_.Get(), DWRITE_FONT_WEIGHT_BOLD, 54.0f, fHero_.GetAddressOf());
  return ok;
}

void Ui::ReleaseTarget() {
  layer_.Reset();
  brush_.Reset();
  target_.Reset();
}

bool Ui::EnsureTarget() {
  if (!d2d_ || !hwnd_ || pixelWidth_ == 0 || pixelHeight_ == 0) return false;
  if (!target_) {
    // 手动填结构体，避免不同 SDK 版本 RenderTargetProperties 重载差异。
    D2D1_RENDER_TARGET_PROPERTIES props = {};
    props.type = D2D1_RENDER_TARGET_TYPE_DEFAULT;
    props.pixelFormat = D2D1::PixelFormat(DXGI_FORMAT_B8G8R8A8_UNORM, D2D1_ALPHA_MODE_IGNORE);
    props.dpiX = 96.0f * scale_;
    props.dpiY = 96.0f * scale_;
    props.usage = D2D1_RENDER_TARGET_USAGE_NONE;
    props.minLevel = D2D1_FEATURE_LEVEL_DEFAULT;

    D2D1_HWND_RENDER_TARGET_PROPERTIES hwndProps = {};
    hwndProps.hwnd = hwnd_;
    hwndProps.pixelSize = D2D1::SizeU(pixelWidth_, pixelHeight_);
    hwndProps.presentOptions = D2D1_PRESENT_OPTIONS_NONE;
    if (FAILED(d2d_->CreateHwndRenderTarget(props, hwndProps, target_.GetAddressOf()))) {
      return false;
    }
    const D2D1_COLOR_F white = {1.0f, 1.0f, 1.0f, 1.0f};
    if (FAILED(target_->CreateSolidColorBrush(white, brush_.GetAddressOf()))) {
      target_.Reset();
      return false;
    }
  } else {
    target_->SetDpi(96.0f * scale_, 96.0f * scale_);
    D2D1_SIZE_U size = target_->GetPixelSize();
    if (size.width != pixelWidth_ || size.height != pixelHeight_) {
      target_->Resize(D2D1::SizeU(pixelWidth_, pixelHeight_));
    }
  }
  return true;
}

void Ui::Resize(UINT pixelWidth, UINT pixelHeight, float dpiScale) {
  pixelWidth_ = pixelWidth;
  pixelHeight_ = pixelHeight;
  scale_ = (dpiScale > 0.1f) ? dpiScale : 1.0f;
  width_ = static_cast<float>(pixelWidth) / scale_;
  height_ = static_cast<float>(pixelHeight) / scale_;
  if (target_) {
    target_->SetDpi(96.0f * scale_, 96.0f * scale_);
    target_->Resize(D2D1::SizeU(pixelWidth, pixelHeight));
  }
  if (hwnd_) InvalidateRect(hwnd_, nullptr, FALSE);
}

void Ui::AddHit(const std::string& id, const D2D1_RECT_F& rect) {
  if (id.empty() || !IsVisibleRect(rect)) return;
  hits_.push_back(Hit{id, rect});
}

std::string Ui::HitTest(float x, float y) const {
  for (auto it = hits_.rbegin(); it != hits_.rend(); ++it) {
    if (Contains(it->rect, x, y)) return it->id;
  }
  return std::string();
}

void Ui::SetHover(const std::string& id) {
  hover_ = id;
}

void Ui::ResetScroll() {
  scrollGames_ = 0.0f;
  scrollSessions_ = 0.0f;
  scrollWallet_ = 0.0f;
}

void Ui::ResetWalletScroll() {
  scrollWallet_ = 0.0f;
}

bool Ui::IsEditId(const std::string& id) {
  return id == "input:server" || id == "input:user" || id == "input:pass" ||
         id == "input:nick" || id == "input:recharge";
}

bool Ui::InputRect(const std::string& id, D2D1_RECT_F& out) const {
  if (id == "input:server") {
    out = serverField_;
    return true;
  }
  if (id == "input:user") {
    out = userField_;
    return true;
  }
  if (id == "input:pass") {
    out = passField_;
    return true;
  }
  if (id == "input:nick") {
    out = nickField_;
    return true;
  }
  if (id == "input:recharge") {
    out = rechargeField_;
    return true;
  }
  return false;
}

size_t Ui::CaretIndexAt(const std::wstring& text, const D2D1_RECT_F& rect, float xDip) const {
  const float inner = xDip - (rect.left + kInputPadX);
  if (inner <= 0.0f) return 0;
  float previous = 0.0f;
  for (size_t i = 0; i <= text.size(); ++i) {
    float width = Measure(text.substr(0, i), fBody_.Get());
    if (width >= inner) {
      if (i == 0) return 0;
      return (inner - previous < width - inner) ? i - 1 : i;
    }
    previous = width;
  }
  return text.size();
}

float Ui::Measure(const std::wstring& text, IDWriteTextFormat* format) const {
  if (!dwrite_ || !format || text.empty()) return 0.0f;
  format->SetWordWrapping(DWRITE_WORD_WRAPPING_NO_WRAP);
  Com<IDWriteTextLayout> layout;
  if (FAILED(dwrite_->CreateTextLayout(text.c_str(), static_cast<UINT32>(text.size()), format,
                                       4096.0f, 4096.0f, layout.GetAddressOf()))) {
    return 0.0f;
  }
  DWRITE_TEXT_METRICS metrics{};
  if (FAILED(layout->GetMetrics(&metrics))) return 0.0f;
  return metrics.widthIncludingTrailingWhitespace;
}

IDWriteInlineObject* Ui::EllipsisSign(IDWriteTextFormat* format) {
  if (!dwrite_ || !format) return nullptr;
  auto it = ellipsis_.find(format);
  if (it != ellipsis_.end()) return it->second.Get();
  Com<IDWriteInlineObject> sign;
  if (FAILED(dwrite_->CreateEllipsisTrimmingSign(format, sign.GetAddressOf()))) return nullptr;
  IDWriteInlineObject* raw = sign.Get();
  ellipsis_[format] = std::move(sign);
  return raw;
}

// ---------------- 绘制原语 ----------------

void Ui::Fill(const D2D1_RECT_F& rect, const D2D1_COLOR_F& color) {
  if (!target_ || !brush_) return;
  brush_->SetColor(color);
  target_->FillRectangle(rect, brush_.Get());
}

void Ui::FillRound(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& color) {
  if (!target_ || !brush_) return;
  brush_->SetColor(color);
  D2D1_ROUNDED_RECT rr = {rect, radius, radius};
  target_->FillRoundedRectangle(rr, brush_.Get());
}

void Ui::StrokeRound(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& color,
                     float width) {
  if (!target_ || !brush_) return;
  brush_->SetColor(color);
  D2D1_ROUNDED_RECT rr = {rect, radius, radius};
  target_->DrawRoundedRectangle(rr, brush_.Get(), width);
}

void Ui::FillRoundGradient(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& top,
                           const D2D1_COLOR_F& bottom) {
  if (!target_) return;
  Com<ID2D1GradientStopCollection> stops;
  D2D1_GRADIENT_STOP gs[2] = {{0.0f, top}, {1.0f, bottom}};
  if (FAILED(target_->CreateGradientStopCollection(gs, 2, D2D1_GAMMA_2_2, D2D1_EXTEND_MODE_CLAMP,
                                                   stops.GetAddressOf()))) {
    return;
  }
  Com<ID2D1LinearGradientBrush> gradient;
  D2D1_LINEAR_GRADIENT_BRUSH_PROPERTIES props = D2D1::LinearGradientBrushProperties(
      D2D1::Point2F(rect.left, rect.top), D2D1::Point2F(rect.left, rect.bottom));
  if (FAILED(target_->CreateLinearGradientBrush(props, stops.Get(), gradient.GetAddressOf()))) {
    return;
  }
  D2D1_ROUNDED_RECT rr = {rect, radius, radius};
  target_->FillRoundedRectangle(rr, gradient.Get());
}

void Ui::FillGradientMasked(const D2D1_RECT_F& maskRect, float radius,
                            const D2D1_RECT_F& fillRect, const D2D1_COLOR_F& from,
                            const D2D1_COLOR_F& to, bool horizontal) {
  if (!target_ || !d2d_ || !IsVisibleRect(fillRect)) return;
  D2D1_ROUNDED_RECT rr = {maskRect, radius, radius};
  Com<ID2D1RoundedRectangleGeometry> geometry;
  if (FAILED(d2d_->CreateRoundedRectangleGeometry(rr, geometry.GetAddressOf()))) return;
  if (!layer_ && FAILED(target_->CreateLayer(layer_.GetAddressOf()))) return;

  Com<ID2D1GradientStopCollection> stops;
  D2D1_GRADIENT_STOP gs[2] = {{0.0f, from}, {1.0f, to}};
  if (FAILED(target_->CreateGradientStopCollection(gs, 2, D2D1_GAMMA_2_2, D2D1_EXTEND_MODE_CLAMP,
                                                   stops.GetAddressOf()))) {
    return;
  }
  Com<ID2D1LinearGradientBrush> gradient;
  D2D1_LINEAR_GRADIENT_BRUSH_PROPERTIES props = D2D1::LinearGradientBrushProperties(
      D2D1::Point2F(fillRect.left, fillRect.top),
      horizontal ? D2D1::Point2F(fillRect.right, fillRect.top)
                 : D2D1::Point2F(fillRect.left, fillRect.bottom));
  if (FAILED(target_->CreateLinearGradientBrush(props, stops.Get(), gradient.GetAddressOf()))) {
    return;
  }

  D2D1_LAYER_PARAMETERS params =
      D2D1::LayerParameters(D2D1::InfiniteRect(), geometry.Get(), D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
  target_->PushLayer(params, layer_.Get());
  target_->FillRectangle(fillRect, gradient.Get());
  target_->PopLayer();
}

void Ui::Text(const std::wstring& text, const D2D1_RECT_F& rect, IDWriteTextFormat* format,
              const D2D1_COLOR_F& color, DWRITE_TEXT_ALIGNMENT align,
              DWRITE_PARAGRAPH_ALIGNMENT valign, bool wrap, bool ellipsis) {
  if (!target_ || !dwrite_ || !format || text.empty()) return;
  const float w = rect.right - rect.left;
  const float h = rect.bottom - rect.top;
  if (w <= 1.0f || h <= 1.0f) return;
  format->SetTextAlignment(align);
  format->SetParagraphAlignment(valign);
  format->SetWordWrapping(wrap ? DWRITE_WORD_WRAPPING_WRAP : DWRITE_WORD_WRAPPING_NO_WRAP);
  brush_->SetColor(color);
  if (!ellipsis) {
    target_->DrawText(text.c_str(), static_cast<UINT32>(text.size()), format, rect, brush_.Get());
    return;
  }
  Com<IDWriteTextLayout> layout;
  if (FAILED(dwrite_->CreateTextLayout(text.c_str(), static_cast<UINT32>(text.size()), format, w,
                                       h, layout.GetAddressOf()))) {
    return;
  }
  DWRITE_TRIMMING trimming = {DWRITE_TRIMMING_GRANULARITY_CHARACTER, 0, 0};
  layout->SetTrimming(&trimming, EllipsisSign(format));
  target_->DrawTextLayout(D2D1::Point2F(rect.left, rect.top), layout.Get(), brush_.Get());
}

void Ui::Scrollbar(const D2D1_RECT_F& view, float contentHeight, float scroll) {
  const float viewHeight = view.bottom - view.top;
  if (contentHeight <= viewHeight + 1.0f || viewHeight <= 0.0f) return;
  const float trackX = view.right + 4.0f;
  const float trackW = 5.0f;
  FillRound(RectF(trackX, view.top, trackX + trackW, view.bottom), trackW * 0.5f,
            Rgb(0xFFFFFF, 0.06f));
  const float ratio = viewHeight / contentHeight;
  float thumbH = std::max(36.0f, viewHeight * ratio);
  const float maxScroll = contentHeight - viewHeight;
  const float t = maxScroll > 0.0f ? std::min(1.0f, std::max(0.0f, scroll / maxScroll)) : 0.0f;
  const float thumbTop = view.top + t * (viewHeight - thumbH);
  FillRound(RectF(trackX, thumbTop, trackX + trackW, thumbTop + thumbH), trackW * 0.5f,
            Rgb(0xFFFFFF, 0.18f));
}

// ---------------- 布局 ----------------

void Ui::Layout(const UiModel& model) {
  tab_ = model.tab;
  hits_.clear();
  chipRects_.clear();
  visibleGames_.clear();
  cardRects_.clear();
  sessionRows_.clear();
  sessionResumeRects_.clear();
  sessionStopRects_.clear();
  qualityRects_.clear();

  if (model.page == Page::Login) {
    LayoutLogin(model);
    return;
  }
  LayoutLobby(model);
  if (model.modal == ModalKind::Quality) {
    hits_.clear();  // 弹窗打开时页面不可点
    LayoutQualityModal(model);
  } else if (model.modal == ModalKind::ConfirmStop) {
    hits_.clear();
    LayoutStopModal(model);
  } else if (model.modal == ModalKind::Wallet) {
    hits_.clear();
    LayoutWalletModal(model);
  } else if (model.modal == ModalKind::Recharge) {
    // 充值对话框叠在钱包之上：先算钱包面板用于绘制，再清掉它的命中，
    // 保证打开充值后只有充值对话框可交互（“取消”回到钱包，不是直接关闭）。
    hits_.clear();
    LayoutWalletModal(model);
    hits_.clear();
    LayoutRechargeModal(model);
  }
}

void Ui::LayoutLogin(const UiModel& model) {
  serverField_ = userField_ = passField_ = nickField_ = RectF(0, 0, 0, 0);
  const float cardW = 424.0f;
  const float pad = 30.0f;
  const float headerH = 36.0f + 8.0f + 20.0f + 26.0f;  // 标题 + 副标题 + 间距
  float blocks = 3.0f * 78.0f;
  if (model.registerMode) blocks += 78.0f;
  const float bottomH = 42.0f + 46.0f + 16.0f + 22.0f + 10.0f + 16.0f + pad;
  const float cardH = pad + headerH + blocks + bottomH;

  float left = (width_ - cardW) * 0.5f;
  if (left < 20.0f) left = 20.0f;
  float top = (height_ - cardH) * 0.5f;
  if (top < 14.0f) top = 14.0f;
  loginCard_ = RectF(left, top, left + cardW, top + cardH);

  const float x0 = loginCard_.left + pad;
  const float x1 = loginCard_.right - pad;
  float y = loginCard_.top + pad + headerH;
  auto placeField = [&](D2D1_RECT_F& out) {
    out = RectF(x0, y + 22.0f, x1, y + 64.0f);
    y += 78.0f;
  };
  placeField(serverField_);
  placeField(userField_);
  placeField(passField_);
  if (model.registerMode) placeField(nickField_);

  loginErrorRect_ = RectF(x0, y + 2.0f, x1, y + 38.0f);
  y += 42.0f;
  loginBtn_ = RectF(x0, y, x1, y + 46.0f);
  y += 46.0f + 16.0f;
  toggleBtn_ = RectF(x0, y, x1, y + 22.0f);

  AddHit("input:server", serverField_);
  AddHit("input:user", userField_);
  AddHit("input:pass", passField_);
  if (model.registerMode) AddHit("input:nick", nickField_);
  AddHit("btn:login", loginBtn_);
  AddHit("btn:toggle", toggleBtn_);
}

void Ui::LayoutLobby(const UiModel& model) {
  topBar_ = RectF(0, 0, width_, kTopBarH);
  const float brandTextW = Measure(L"CG 云游戏", fH2_.Get());
  const float tabX = kPagePad + 30.0f + 12.0f + brandTextW + 30.0f;
  tabGames_ = RectF(tabX, 14.0f, tabX + 96.0f, 50.0f);
  tabSessions_ = RectF(tabGames_.right + 8.0f, 14.0f, tabGames_.right + 8.0f + 96.0f, 50.0f);

  const float right = width_ - kPagePad;
  logoutBtn_ = RectF(right - 92.0f, 14.0f, right, 50.0f);
  refreshBtn_ = RectF(logoutBtn_.left - 10.0f - 78.0f, 14.0f, logoutBtn_.left - 10.0f, 50.0f);

  std::wstring balanceText = L"余额  " + (model.balanceKnown ? FormatMoneyW(model.balanceCents)
                                                            : std::wstring(L"--"));
  float balanceW = std::max(150.0f, Measure(balanceText, fBody_.Get()) + 30.0f);
  balancePill_ = RectF(refreshBtn_.left - 12.0f - balanceW, 14.0f, refreshBtn_.left - 12.0f, 50.0f);
  busyRect_ = RectF(tabSessions_.right + 16.0f, 14.0f, balancePill_.left - 12.0f, 50.0f);

  AddHit("btn:tab:games", tabGames_);
  AddHit("btn:tab:sessions", tabSessions_);
  AddHit("btn:wallet", balancePill_);
  AddHit("btn:refresh", refreshBtn_);
  AddHit("btn:logout", logoutBtn_);

  if (model.tab == LobbyTab::Games) {
    LayoutGames(model);
  } else {
    LayoutSessions(model);
  }
}

void Ui::LayoutGames(const UiModel& model) {
  chipRects_.clear();
  const float chipY = kTopBarH + 22.0f;
  float x = kPagePad;
  for (const auto& category : model.categories) {
    const float w = Measure(CategoryLabel(category), fSmall_.Get()) + 32.0f;
    D2D1_RECT_F chip = RectF(x, chipY, x + w, chipY + 32.0f);
    chipRects_.push_back(chip);
    AddHit("btn:filter:" + ToUtf8(category), chip);
    x += w + 10.0f;
  }

  const float viewTop = chipY + 32.0f + 18.0f;
  gamesView_ = RectF(kPagePad, viewTop, width_ - kPagePad - 12.0f, height_ - 24.0f);
  const float viewW = gamesView_.right - gamesView_.left;
  if (viewW <= 60.0f) return;
  const float cardW = (viewW - 2.0f * kCardGap) / 3.0f;

  visibleGames_.clear();
  for (const auto& game : model.games) {
    if (MatchesFilter(model, game)) visibleGames_.push_back(&game);
  }
  const size_t rows = (visibleGames_.size() + 2) / 3;
  gamesContent_ = rows > 0 ? static_cast<float>(rows) * (kCardH + kCardGap) - kCardGap : 0.0f;
  const float viewH = gamesView_.bottom - gamesView_.top;
  const float maxScroll = std::max(0.0f, gamesContent_ - viewH);
  scrollGames_ = std::min(std::max(0.0f, scrollGames_), maxScroll);

  cardRects_.clear();
  for (size_t i = 0; i < visibleGames_.size(); ++i) {
    const size_t row = i / 3;
    const size_t col = i % 3;
    const float left = gamesView_.left + static_cast<float>(col) * (cardW + kCardGap);
    const float top = gamesView_.top - scrollGames_ +
                      static_cast<float>(row) * (kCardH + kCardGap);
    D2D1_RECT_F card = RectF(left, top, left + cardW, top + kCardH);
    cardRects_.push_back(card);
    const D2D1_RECT_F visible = Intersect(card, gamesView_);
    if (IsVisibleRect(visible)) AddHit(IdForGame(visibleGames_[i]->id), visible);
  }
}

void Ui::LayoutSessions(const UiModel& model) {
  sessionsView_ = RectF(kPagePad, kTopBarH + 24.0f, width_ - kPagePad - 12.0f, height_ - 24.0f);
  sessionList_ = RectF(sessionsView_.left, sessionsView_.top + 44.0f, sessionsView_.right - 10.0f,
                       sessionsView_.bottom - 8.0f);
  sessionsContent_ = static_cast<float>(model.sessions.size()) * kRowH;
  const float listH = sessionList_.bottom - sessionList_.top;
  const float maxScroll = std::max(0.0f, sessionsContent_ - listH);
  scrollSessions_ = std::min(std::max(0.0f, scrollSessions_), maxScroll);

  sessionRows_.clear();
  sessionResumeRects_.clear();
  sessionStopRects_.clear();
  for (size_t i = 0; i < model.sessions.size(); ++i) {
    const float top = sessionList_.top - scrollSessions_ + static_cast<float>(i) * kRowH;
    D2D1_RECT_F row = RectF(sessionList_.left + 1.0f, top, sessionList_.right - 1.0f, top + kRowH);
    sessionRows_.push_back(row);
    // 右侧对齐：结束在最右，继续在其左侧；creating 显示禁用的继续，closed 两个都不显示。
    const D2D1_RECT_F stop =
        RectF(row.right - 78.0f, top + 15.0f, row.right - 20.0f, top + 45.0f);
    const D2D1_RECT_F resume =
        RectF(row.right - 144.0f, top + 15.0f, row.right - 86.0f, top + 45.0f);
    sessionResumeRects_.push_back(resume);
    sessionStopRects_.push_back(stop);
    const D2D1_RECT_F visibleResume = Intersect(resume, sessionList_);
    if (IsVisibleRect(visibleResume) && model.sessions[i].status == L"running" &&
        model.resumeSessionId == 0) {
      AddHit(IdForResume(model.sessions[i].id), visibleResume);
    }
    const D2D1_RECT_F visible = Intersect(stop, sessionList_);
    if (IsVisibleRect(visible) && CanStop(model.sessions[i].status)) {
      AddHit(IdForStop(model.sessions[i].id), visible);
    }
  }
}

void Ui::LayoutQualityModal(const UiModel& model) {
  (void)model;
  const auto& specs = SupportedQualities();
  const int count = static_cast<int>(specs.size());
  constexpr int kColumns = 2;
  const int rows = count > 0 ? (count + kColumns - 1) / kColumns : 0;
  constexpr float kOptionH = 68.0f;
  constexpr float kGapX = 12.0f;
  constexpr float kGapY = 12.0f;
  constexpr float kGridTop = 96.0f;
  constexpr float kPadX = 26.0f;

  const float pw = 720.0f;
  const float innerW = pw - 2.0f * kPadX;
  const float optionW = (innerW - kGapX) * 0.5f;
  const float gridH =
      rows > 0 ? static_cast<float>(rows) * kOptionH + static_cast<float>(rows - 1) * kGapY : 0.0f;
  const float ph = kGridTop + gridH + 22.0f + 44.0f + 26.0f;

  const float left = (width_ - pw) * 0.5f;
  const float top = (height_ - ph) * 0.5f;
  modalPanel_ = RectF(left, top, left + pw, top + ph);

  qualityRects_.clear();
  const float x0 = modalPanel_.left + kPadX;
  for (int i = 0; i < count; ++i) {
    const int col = i % kColumns;
    const int row = i / kColumns;
    const float x = x0 + static_cast<float>(col) * (optionW + kGapX);
    const float y = modalPanel_.top + kGridTop + static_cast<float>(row) * (kOptionH + kGapY);
    D2D1_RECT_F rect = RectF(x, y, x + optionW, y + kOptionH);
    qualityRects_.push_back(rect);
    AddHit(std::string("btn:quality:") + ToUtf8(specs[i].value), rect);
  }

  const float x1 = modalPanel_.right - kPadX;
  const float btnW = (x1 - x0 - 12.0f) * 0.5f;
  const float btnY = modalPanel_.bottom - 26.0f - 44.0f;
  modalCancel_ = RectF(x0, btnY, x0 + btnW, btnY + 44.0f);
  modalConfirm_ = RectF(x0 + btnW + 12.0f, btnY, x1, btnY + 44.0f);
  AddHit("btn:modal:cancel", modalCancel_);
  AddHit("btn:modal:start", modalConfirm_);
}

void Ui::LayoutStopModal(const UiModel& model) {
  (void)model;
  const float pw = 440.0f;
  const float ph = 236.0f;
  const float left = (width_ - pw) * 0.5f;
  const float top = (height_ - ph) * 0.5f;
  modalPanel_ = RectF(left, top, left + pw, top + ph);
  const float x0 = modalPanel_.left + 26.0f;
  const float x1 = modalPanel_.right - 26.0f;
  const float btnW = (x1 - x0 - 12.0f) * 0.5f;
  const float btnY = modalPanel_.bottom - 26.0f - 44.0f;
  modalStopCancel_ = RectF(x0, btnY, x0 + btnW, btnY + 44.0f);
  modalStopConfirm_ = RectF(x0 + btnW + 12.0f, btnY, x1, btnY + 44.0f);
  AddHit("btn:modal:cancel", modalStopCancel_);
  AddHit("btn:modal:confirmStop", modalStopConfirm_);
}

void Ui::LayoutWalletModal(const UiModel& model) {
  const float pw = std::min(880.0f, width_ - 40.0f);
  const float ph = std::min(620.0f, height_ - 60.0f);
  const float left = (width_ - pw) * 0.5f;
  const float top = (height_ - ph) * 0.5f;
  walletPanel_ = RectF(left, top, left + pw, top + ph);
  modalPanel_ = walletPanel_;  // App 用它判断点击是否落在弹窗内

  const float x0 = walletPanel_.left + 26.0f;
  const float x1 = walletPanel_.right - 26.0f;
  const float btnY = walletPanel_.bottom - 26.0f - 44.0f;
  walletClose_ = RectF(x1 - 96.0f, btnY, x1, btnY + 44.0f);
  walletRecharge_ =
      RectF(walletClose_.left - 12.0f - 130.0f, btnY, walletClose_.left - 12.0f, btnY + 44.0f);
  walletRefresh_ =
      RectF(walletRecharge_.left - 12.0f - 92.0f, btnY, walletRecharge_.left - 12.0f, btnY + 44.0f);

  walletList_ = RectF(x0, walletPanel_.top + 168.0f, x1, btnY - 16.0f);
  const float listH = walletList_.bottom - walletList_.top;
  walletContent_ = static_cast<float>(model.walletTx.size()) * kWalletRowH;
  const float maxScroll = std::max(0.0f, walletContent_ - listH);
  scrollWallet_ = std::min(std::max(0.0f, scrollWallet_), maxScroll);

  walletRows_.clear();
  for (size_t i = 0; i < model.walletTx.size(); ++i) {
    const float rowTop =
        walletList_.top - scrollWallet_ + static_cast<float>(i) * kWalletRowH;
    walletRows_.push_back(RectF(x0, rowTop, x1, rowTop + kWalletRowH));
  }

  AddHit("btn:wallet:refresh", walletRefresh_);
  // 控制面关闭演示充值时按钮不参与命中，避免“点了才报 403”。
  if (!model.walletDemoRechargeOff) AddHit("btn:wallet:recharge", walletRecharge_);
  AddHit("btn:wallet:close", walletClose_);
}

void Ui::LayoutRechargeModal(const UiModel& model) {
  (void)model;
  const float pw = std::min(460.0f, width_ - 60.0f);
  const float ph = 316.0f;
  const float left = (width_ - pw) * 0.5f;
  const float top = (height_ - ph) * 0.5f;
  rechargePanel_ = RectF(left, top, left + pw, top + ph);
  modalPanel_ = rechargePanel_;

  const float x0 = rechargePanel_.left + 26.0f;
  const float x1 = rechargePanel_.right - 26.0f;
  rechargeField_ = RectF(x0, top + 122.0f, x1, top + 164.0f);
  rechargeErrorRect_ = RectF(x0, top + 198.0f, x1, top + 224.0f);
  const float btnW = (x1 - x0 - 12.0f) * 0.5f;
  const float btnY = rechargePanel_.bottom - 24.0f - 44.0f;
  rechargeCancel_ = RectF(x0, btnY, x0 + btnW, btnY + 44.0f);
  rechargeConfirm_ = RectF(x0 + btnW + 12.0f, btnY, x1, btnY + 44.0f);

  AddHit("input:recharge", rechargeField_);
  AddHit("btn:recharge:cancel", rechargeCancel_);
  AddHit("btn:recharge:confirm", rechargeConfirm_);
}

bool Ui::Wheel(float xDip, float yDip, float delta) {
  if (tab_ == LobbyTab::Games) return WheelGames(xDip, yDip, delta);
  return WheelSessions(xDip, yDip, delta);
}

bool Ui::WheelGames(float xDip, float yDip, float delta) {
  if (!Contains(gamesView_, xDip, yDip)) return false;
  const float step = -delta / 120.0f * 60.0f;
  {
    const float viewH = gamesView_.bottom - gamesView_.top;
    const float maxScroll = std::max(0.0f, gamesContent_ - viewH);
    const float next = std::min(std::max(0.0f, scrollGames_ + step), maxScroll);
    if (next == scrollGames_) return false;
    scrollGames_ = next;
    return true;
  }
}

bool Ui::WheelSessions(float xDip, float yDip, float delta) {
  if (!Contains(sessionList_, xDip, yDip)) return false;
  const float step = -delta / 120.0f * 60.0f;
  const float viewH = sessionList_.bottom - sessionList_.top;
  const float maxScroll = std::max(0.0f, sessionsContent_ - viewH);
  const float next = std::min(std::max(0.0f, scrollSessions_ + step), maxScroll);
  if (next == scrollSessions_) return false;
  scrollSessions_ = next;
  return true;
}

bool Ui::WheelWallet(float xDip, float yDip, float delta) {
  if (!Contains(walletList_, xDip, yDip)) return false;
  const float step = -delta / 120.0f * 60.0f;
  const float viewH = walletList_.bottom - walletList_.top;
  const float maxScroll = std::max(0.0f, walletContent_ - viewH);
  const float next = std::min(std::max(0.0f, scrollWallet_ + step), maxScroll);
  if (next == scrollWallet_) return false;
  scrollWallet_ = next;
  return true;
}

// ---------------- 绘制 ----------------

void Ui::Paint(const UiModel& model) {
  Layout(model);
  if (!EnsureTarget()) return;
  target_->BeginDraw();
  target_->SetTransform(D2D1::Matrix3x2F::Identity());
  PaintBackground();
  if (model.page == Page::Login) {
    PaintLogin(model);
  } else {
    PaintLobby(model);
  }
  PaintToasts(model);
  if (model.modal == ModalKind::Quality) {
    PaintQualityModal(model);
  } else if (model.modal == ModalKind::ConfirmStop) {
    PaintStopModal(model);
  } else if (model.modal == ModalKind::Wallet) {
    PaintWalletModal(model);
  } else if (model.modal == ModalKind::Recharge) {
    // 充值对话框是钱包之上的一层：先画钱包（含遮罩），再画充值面板。
    PaintWalletModal(model);
    PaintRechargeModal(model);
  }
  const HRESULT hr = target_->EndDraw();
  if (hr == D2DERR_RECREATE_TARGET) ReleaseTarget();
}

void Ui::PaintBackground() {
  if (!target_) return;
  Com<ID2D1GradientStopCollection> stops;
  D2D1_GRADIENT_STOP gs[2] = {{0.0f, kBgTop}, {1.0f, kBgBottom}};
  if (SUCCEEDED(target_->CreateGradientStopCollection(gs, 2, D2D1_GAMMA_2_2,
                                                      D2D1_EXTEND_MODE_CLAMP,
                                                      stops.GetAddressOf()))) {
    Com<ID2D1LinearGradientBrush> brush;
    D2D1_LINEAR_GRADIENT_BRUSH_PROPERTIES props = D2D1::LinearGradientBrushProperties(
        D2D1::Point2F(0.0f, 0.0f), D2D1::Point2F(0.0f, height_));
    if (SUCCEEDED(target_->CreateLinearGradientBrush(props, stops.Get(), brush.GetAddressOf()))) {
      target_->FillRectangle(RectF(0.0f, 0.0f, width_, height_), brush.Get());
    }
  }
  brush_->SetColor(Rgb(0x2E5BFF, 0.07f));
  D2D1_ELLIPSE glow1 = {D2D1::Point2F(width_ * 0.80f, height_ * 0.04f), 400.0f, 320.0f};
  target_->FillEllipse(glow1, brush_.Get());
  brush_->SetColor(Rgb(0x8B5CF6, 0.05f));
  D2D1_ELLIPSE glow2 = {D2D1::Point2F(width_ * 0.08f, height_ * 0.98f), 360.0f, 300.0f};
  target_->FillEllipse(glow2, brush_.Get());
}

void Ui::PaintButton(const std::string& id, const D2D1_RECT_F& rect, const std::wstring& label,
                     bool primary, bool disabled) {
  const bool hovered = (hover_ == id) && !disabled;
  if (primary) {
    if (disabled) {
      FillRound(rect, 10.0f, Rgb(0x2A3242));
    } else {
      FillRoundGradient(rect, 10.0f, hovered ? kAccentLight : kAccent, kAccent2);
    }
    const D2D1_COLOR_F color = disabled ? kFaint : Rgb(0xFFFFFF);
    Text(label, rect, fBodyBold_, color, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  } else {
    FillRound(rect, 10.0f, hovered ? kPanelHover : kPanel2);
    StrokeRound(rect, 10.0f, hovered ? kAccent : kBorder);
    Text(label, rect, fBodyBold_, disabled ? kFaint : kText, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  }
}

void Ui::PaintChip(const std::string& id, const D2D1_RECT_F& rect, const std::wstring& label,
                   bool active) {
  const bool hovered = (hover_ == id);
  if (active) {
    FillRound(rect, 16.0f, Rgb(0x3D7BFF, 0.16f));
    StrokeRound(rect, 16.0f, Rgb(0x3D7BFF, 0.65f));
  } else {
    FillRound(rect, 16.0f, hovered ? kPanelHover : kPanel2);
    StrokeRound(rect, 16.0f, hovered ? Rgb(0x3D7BFF, 0.45f) : kBorder);
  }
  Text(label, rect, fSmall_, active ? kAccentLight : (hovered ? kText : kMuted),
       DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
}

void Ui::PaintInput(const EditState* edit, const D2D1_RECT_F& rect, bool focused,
                    bool caretVisible) {
  FillRound(rect, 10.0f, kInputBg);
  StrokeRound(rect, 10.0f, focused ? kAccent : kBorder, focused ? 1.6f : 1.0f);
  if (!edit) return;

  const float innerLeft = rect.left + kInputPadX;
  const float innerRight = rect.right - kInputPadX;
  const float innerW = innerRight - innerLeft;
  if (innerW <= 4.0f) return;

  const std::wstring shown =
      edit->password ? std::wstring(edit->text.size(), L'•') : edit->text;
  const float caretY1 = rect.top + 13.0f;
  const float caretY2 = rect.bottom - 13.0f;

  if (shown.empty()) {
    Text(edit->placeholder, RectF(innerLeft, rect.top, innerRight, rect.bottom), fBody_, kFaint);
    if (focused && caretVisible) {
      brush_->SetColor(kAccent);
      target_->DrawLine(D2D1::Point2F(innerLeft, caretY1), D2D1::Point2F(innerLeft, caretY2),
                        brush_.Get(), 1.6f);
    }
    return;
  }

  const size_t caret = std::min(edit->caret, shown.size());
  const float caretX = Measure(shown.substr(0, caret), fBody_.Get());
  const float shift = std::max(0.0f, caretX - innerW);
  const float textWidth = Measure(shown, fBody_.Get()) + 6.0f;

  target_->PushAxisAlignedClip(RectF(innerLeft, rect.top + 1.0f, innerRight, rect.bottom - 1.0f),
                               D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
  Text(shown, RectF(innerLeft - shift, rect.top, innerLeft - shift + textWidth, rect.bottom),
       fBody_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, false,
       false);
  target_->PopAxisAlignedClip();

  if (focused && caretVisible) {
    const float cx = innerLeft + caretX - shift;
    brush_->SetColor(kAccent);
    target_->DrawLine(D2D1::Point2F(cx, caretY1), D2D1::Point2F(cx, caretY2), brush_.Get(), 1.6f);
  }
}

void Ui::PaintLogin(const UiModel& model) {
  FillRound(Inflate(loginCard_, 6.0f), 24.0f, Rgb(0x3D7BFF, 0.05f));
  FillRound(loginCard_, 18.0f, kPanel);
  StrokeRound(loginCard_, 18.0f, kBorder);

  const float x0 = loginCard_.left + 30.0f;
  const float x1 = loginCard_.right - 30.0f;
  float y = loginCard_.top + 30.0f;

  Text(model.registerMode ? L"注册云游戏账号" : L"CG 云游戏",
       RectF(x0, y, x1, y + 36.0f), fTitle_, kText, DWRITE_TEXT_ALIGNMENT_CENTER,
       DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  y += 36.0f + 8.0f;
  Text(model.registerMode ? L"注册后即可选择游戏开始串流" : L"登录后选择游戏，一键开始串流",
       RectF(x0, y, x1, y + 20.0f), fSmall_, kMuted, DWRITE_TEXT_ALIGNMENT_CENTER,
       DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  auto label = [&](const wchar_t* text, const D2D1_RECT_F& field) {
    Text(text, RectF(field.left, field.top - 24.0f, field.right, field.top - 6.0f), fTiny_, kMuted,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  };
  label(L"服务器地址", serverField_);
  label(L"账号", userField_);
  label(L"密码", passField_);
  if (model.registerMode) label(L"昵称（可选，默认同账号）", nickField_);

  PaintInput(model.serverEdit, serverField_,
             model.serverEdit != nullptr && model.serverEdit->focused, model.caretVisible);
  PaintInput(model.userEdit, userField_,
             model.userEdit != nullptr && model.userEdit->focused, model.caretVisible);
  PaintInput(model.passEdit, passField_,
             model.passEdit != nullptr && model.passEdit->focused, model.caretVisible);
  if (model.registerMode) {
    PaintInput(model.nickEdit, nickField_,
               model.nickEdit != nullptr && model.nickEdit->focused, model.caretVisible);
  }

  if (!model.loginError.empty()) {
    Text(model.loginError, loginErrorRect_, fSmall_, kDanger, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  } else if (!model.loginInfo.empty()) {
    Text(model.loginInfo, loginErrorRect_, fSmall_, kMuted, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  } else {
    // 不在提示文案里写死端口：同一个客户端可能连本机、局域网或反向代理后的控制面。
    Text(L"支持 http/https，请填写控制面服务器地址；配置保存在 %APPDATA%\\cg-client\\config.json",
         loginErrorRect_, fTiny_, kFaint, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  }

  std::wstring primaryLabel = model.registerMode ? L"注 册" : L"登 录";
  if (model.busy) primaryLabel = model.registerMode ? L"注册中…" : L"登录中…";
  PaintButton("btn:login", loginBtn_, primaryLabel, true, model.busy);

  const std::wstring toggleText =
      model.registerMode ? L"已有账号？返回登录" : L"还没有账号？立即注册";
  Text(toggleText, toggleBtn_, fSmall_, hover_ == "btn:toggle" ? kAccentLight : kAccent,
       DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  Text(L"客户端 v" + model.version + L" · 串流由 cg-player.exe 播放",
       RectF(x0, toggleBtn_.bottom + 10.0f, x1, toggleBtn_.bottom + 26.0f), fTiny_, kFaint,
       DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
}

void Ui::PaintLobby(const UiModel& model) {
  PaintTopBar(model);
  if (model.tab == LobbyTab::Games) {
    PaintGames(model);
  } else {
    PaintSessions(model);
  }
}

void Ui::PaintTopBar(const UiModel& model) {
  Fill(topBar_, kTopBg);
  brush_->SetColor(kBorder);
  target_->DrawLine(D2D1::Point2F(0.0f, kTopBarH - 0.5f),
                    D2D1::Point2F(width_, kTopBarH - 0.5f), brush_.Get(), 1.0f);

  const D2D1_RECT_F logo = RectF(kPagePad, 17.0f, kPagePad + 30.0f, 47.0f);
  FillRoundGradient(logo, 9.0f, kAccent, kAccent2);
  Text(L"CG", logo, fSmall_, Rgb(0xFFFFFF), DWRITE_TEXT_ALIGNMENT_CENTER,
       DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(L"CG 云游戏", RectF(kPagePad + 42.0f, 0.0f, tabGames_.left - 22.0f, kTopBarH), fH2_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  auto tab = [&](const std::string& id, const D2D1_RECT_F& rect, const std::wstring& text,
                 bool active) {
    const bool hovered = hover_ == id;
    FillRound(rect, 9.0f, active ? kPanel2 : (hovered ? kPanel : Rgb(0x000000, 0.0f)));
    if (active) StrokeRound(rect, 9.0f, kBorder);
    Text(text, rect, fBodyBold_, active ? kText : (hovered ? kText : kMuted),
         DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  };
  tab("btn:tab:games", tabGames_, L"游戏库", model.tab == LobbyTab::Games);
  tab("btn:tab:sessions", tabSessions_, L"我的会话", model.tab == LobbyTab::Sessions);

  // 余额胶囊是钱包入口：悬停时高亮边框，提示可点击。
  const bool walletHovered = hover_ == "btn:wallet";
  FillRound(balancePill_, 10.0f, walletHovered ? kPanelHover : kPanel);
  StrokeRound(balancePill_, 10.0f, walletHovered ? kAccent : kBorder);
  Text(L"余额", RectF(balancePill_.left + 14.0f, balancePill_.top, balancePill_.left + 52.0f,
                     balancePill_.bottom),
       fTiny_, kMuted, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(model.balanceKnown ? FormatMoneyW(model.balanceCents) : L"--",
       RectF(balancePill_.left + 52.0f, balancePill_.top, balancePill_.right - 14.0f,
             balancePill_.bottom),
       fBodyBold_, model.balanceKnown ? (walletHovered ? kAccentLight : kText) : kMuted,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  if (model.busy) {
    Text(model.busyText.empty() ? L"加载中…" : model.busyText, busyRect_, fSmall_, kMuted,
         DWRITE_TEXT_ALIGNMENT_TRAILING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  } else if (!model.nickname.empty()) {
    std::wstring who = model.nickname;
    if (model.role == L"admin") who += L" · 管理员";
    Text(who, busyRect_, fSmall_, kFaint, DWRITE_TEXT_ALIGNMENT_TRAILING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  }

  PaintButton("btn:refresh", refreshBtn_, L"刷新", false);
  PaintButton("btn:logout", logoutBtn_, L"退出登录", false);
}

void Ui::PaintGames(const UiModel& model) {
  for (size_t i = 0; i < chipRects_.size() && i < model.categories.size(); ++i) {
    const std::wstring& category = model.categories[i];
    const bool active = (model.activeCategory == category) ||
                        (model.activeCategory.empty() && category == L"全部");
    PaintChip("btn:filter:" + ToUtf8(category), chipRects_[i], CategoryLabel(category), active);
  }

  target_->PushAxisAlignedClip(gamesView_, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
  for (size_t i = 0; i < visibleGames_.size() && i < cardRects_.size(); ++i) {
    const D2D1_RECT_F card = cardRects_[i];
    if (!IsVisibleRect(Intersect(card, gamesView_))) continue;
    const GameCard& game = *visibleGames_[i];
    const bool hovered = hover_ == IdForGame(game.id);

    FillRound(card, kCardRadius, hovered ? Rgb(0x1B2230) : kPanel);
    const float infoTop = card.bottom - 82.0f;
    const Palette palette = PaletteFor(game.id);
    FillGradientMasked(card, kCardRadius, RectF(card.left, card.top, card.right, infoTop + 1.0f),
                       Rgb(palette.from), Rgb(palette.to), true);

    Text(FirstChar(game.name), RectF(card.left, card.top, card.right, infoTop), fHero_,
         Rgb(0xFFFFFF, 0.22f), DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    const std::wstring category = CategoryLabel(game.category);
    const float tagW = Measure(category, fTiny_.Get()) + 18.0f;
    const D2D1_RECT_F tag = RectF(card.left + 14.0f, card.top + 14.0f, card.left + 14.0f + tagW,
                                  card.top + 34.0f);
    FillRound(tag, 10.0f, Rgb(0x000000, 0.35f));
    Text(category, tag, fTiny_, Rgb(0xFFFFFF, 0.85f), DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    Text(game.name, RectF(card.left + 16.0f, infoTop + 12.0f, card.right - 16.0f,
                          infoTop + 38.0f),
         fCardName_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(FormatCentsW(game.pricePerMinuteCents) + L" 元/分钟",
         RectF(card.left + 16.0f, infoTop + 42.0f, card.right - 16.0f, infoTop + 68.0f), fSmall_,
         hovered ? kAccentLight : kMuted, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    StrokeRound(card, kCardRadius, hovered ? kAccent : kBorder, hovered ? 1.6f : 1.0f);
  }
  target_->PopAxisAlignedClip();

  if (visibleGames_.empty()) {
    const std::wstring message =
        !model.games.empty()
            ? L"该分类下暂无游戏"
            : (model.busy ? L"正在加载游戏库…"
                          : L"没有可用的游戏，请确认服务端已初始化数据后点击「刷新」");
    Text(message, gamesView_, fBody_, kMuted, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  }
  Scrollbar(gamesView_, gamesContent_, scrollGames_);
}

void Ui::PaintSessions(const UiModel& model) {
  FillRound(sessionsView_, 14.0f, kPanel);
  StrokeRound(sessionsView_, 14.0f, kBorder);

  Text(L"我的会话", RectF(sessionsView_.left + 20.0f, sessionsView_.top + 10.0f,
                          sessionsView_.left + 140.0f, sessionsView_.top + 38.0f),
       fH2_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(L"共 " + std::to_wstring(model.sessions.size()) + L" 条",
       RectF(sessionsView_.right - 160.0f, sessionsView_.top + 10.0f,
             sessionsView_.right - 20.0f, sessionsView_.top + 38.0f),
       fSmall_, kMuted, DWRITE_TEXT_ALIGNMENT_TRAILING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  const SessionColumns cols = ComputeColumns(sessionList_);
  auto header = [&](const wchar_t* text, float x, float width, bool rightAlign) {
    Text(text, RectF(x, sessionsView_.top + 6.0f, x + width, sessionsView_.top + 40.0f), fTiny_,
         kMuted, rightAlign ? DWRITE_TEXT_ALIGNMENT_TRAILING : DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  };
  header(L"会话号", cols.no, 180.0f, false);
  header(L"游戏", cols.game, cols.status - cols.game - 16.0f, false);
  header(L"状态", cols.status, 80.0f, false);
  header(L"画质", cols.quality, 80.0f, false);
  header(L"时长", cols.duration, 80.0f, false);
  header(L"费用", cols.cost, 90.0f, false);
  header(L"操作", cols.action, 80.0f, false);

  target_->PushAxisAlignedClip(sessionList_, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
  for (size_t i = 0; i < model.sessions.size() && i < sessionRows_.size(); ++i) {
    const SessionRow& row = model.sessions[i];
    const D2D1_RECT_F rect = sessionRows_[i];
    if (!IsVisibleRect(Intersect(rect, sessionList_))) continue;
    const bool hovered = hover_ == IdForStop(row.id) || hover_ == IdForResume(row.id);

    Fill(rect, hovered ? kPanel2 : (i % 2 == 0 ? Rgb(0x181E29) : Rgb(0x151A23)));
    brush_->SetColor(Rgb(0xFFFFFF, 0.04f));
    target_->DrawLine(D2D1::Point2F(rect.left, rect.bottom - 0.5f),
                      D2D1::Point2F(rect.right, rect.bottom - 0.5f), brush_.Get(), 1.0f);

    Text(row.sessionNo, RectF(cols.no, rect.top, cols.no + 185.0f, rect.bottom), fBody_, kText,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    if (row.lastError.empty()) {
      Text(row.gameName, RectF(cols.game, rect.top + 8.0f, cols.status - 16.0f,
                               rect.bottom - 8.0f),
           fBody_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    } else {
      // 有错误信息时拆成两行：游戏名在上，错误在下，避免文字重叠。
      Text(row.gameName, RectF(cols.game, rect.top + 4.0f, cols.status - 16.0f,
                               rect.top + 30.0f),
           fBody_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
      Text(row.lastError, RectF(cols.game, rect.top + 30.0f, cols.status - 16.0f,
                                rect.top + 56.0f),
           fTiny_, kDanger, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    }

    const StatusStyle style = StyleForStatus(row.status);
    const float chipW = Measure(style.label, fTiny_.Get()) + 22.0f;
    const D2D1_RECT_F chip = RectF(cols.status, rect.top + 17.0f, cols.status + chipW,
                                   rect.top + 43.0f);
    FillRound(chip, 13.0f, style.bg);
    Text(style.label, chip, fTiny_, style.fg, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    Text(QualityDisplayLabel(row.quality), RectF(cols.quality, rect.top, cols.quality + 90.0f,
                                         rect.bottom),
         fSmall_, kMuted, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(FormatDurationW(row.usedSeconds + row.liveExtraSeconds),
         RectF(cols.duration, rect.top, cols.duration + 90.0f, rect.bottom), fBody_, kText,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(FormatCentsW(row.billedCents) + L" 元",
         RectF(cols.cost, rect.top, cols.cost + 100.0f, rect.bottom), fBody_, kText,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    if ((row.status == L"running" || row.status == L"creating") &&
        i < sessionResumeRects_.size()) {
      // creating 还没就绪：画出来但禁用；重连请求进行中同样禁用，避免重复 ticket。
      const bool resumeDisabled = row.status != L"running" || model.resumeSessionId != 0;
      PaintButton(IdForResume(row.id), sessionResumeRects_[i], L"继续", false, resumeDisabled);
    }
    if (CanStop(row.status) && i < sessionStopRects_.size()) {
      PaintButton(IdForStop(row.id), sessionStopRects_[i], L"结束", false);
    } else if (row.status != L"running") {
      Text(L"—", RectF(cols.action, rect.top, cols.action + 124.0f, rect.bottom), fSmall_, kFaint,
           DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    }
  }
  target_->PopAxisAlignedClip();

  if (model.sessions.empty()) {
    // 有数据时不覆盖表格；加载失败只保留右下角 toast，避免文字压在行上。
    if (!model.sessionsError.empty()) {
      Text(model.sessionsError, sessionsView_, fBody_, kDanger, DWRITE_TEXT_ALIGNMENT_CENTER,
           DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
    } else {
      Text(model.busy ? L"正在加载会话…" : L"暂无会话，去「游戏库」启动一个吧", sessionsView_,
           fBody_, kMuted, DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true,
           false);
    }
  }
  Scrollbar(sessionList_, sessionsContent_, scrollSessions_);
}

void Ui::PaintQualityModal(const UiModel& model) {
  Fill(RectF(0.0f, 0.0f, width_, height_), Rgb(0x000000, 0.62f));
  FillRound(modalPanel_, 18.0f, kPanel);
  StrokeRound(modalPanel_, 18.0f, Rgb(0x3D7BFF, 0.35f));

  const float x0 = modalPanel_.left + 26.0f;
  const float x1 = modalPanel_.right - 26.0f;
  Text(L"启动会话", RectF(x0, modalPanel_.top + 24.0f, x1, modalPanel_.top + 54.0f), fH2_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(model.modalGameName.empty() ? L"选择画质后开始串流" : model.modalGameName,
       RectF(x0, modalPanel_.top + 58.0f, x1, modalPanel_.top + 82.0f), fSmall_, kMuted,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  const auto& specs = SupportedQualities();
  for (size_t i = 0; i < specs.size() && i < qualityRects_.size(); ++i) {
    const D2D1_RECT_F rect = qualityRects_[i];
    const QualitySpec& spec = specs[i];
    const std::string id = "btn:quality:" + ToUtf8(spec.value);
    const bool selected = model.quality == spec.value;
    const bool hovered = hover_ == id;

    FillRound(rect, 12.0f, selected ? Rgb(0x3D7BFF, 0.14f) : (hovered ? kPanelHover : kPanel2));
    StrokeRound(rect, 12.0f, selected ? Rgb(0x3D7BFF, 0.75f) : kBorder);

    const float cy = (rect.top + rect.bottom) * 0.5f;
    brush_->SetColor(selected ? kAccent : kBorder);
    D2D1_ELLIPSE ring = {D2D1::Point2F(rect.left + 24.0f, cy), 8.0f, 8.0f};
    target_->DrawEllipse(ring, brush_.Get(), 1.6f);
    if (selected) {
      brush_->SetColor(kAccent);
      D2D1_ELLIPSE dot = {D2D1::Point2F(rect.left + 24.0f, cy), 4.0f, 4.0f};
      target_->FillEllipse(dot, brush_.Get());
    }

    const float titleRight = spec.recommended ? rect.right - 80.0f : rect.right - 16.0f;
    Text(std::wstring(spec.title),
         RectF(rect.left + 46.0f, rect.top + 8.0f, titleRight, rect.top + 32.0f), fBodyBold_, kText,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(std::wstring(spec.detail),
         RectF(rect.left + 46.0f, rect.top + 33.0f, rect.right - 16.0f, rect.top + 57.0f), fTiny_,
         kMuted, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

    if (spec.recommended) {
      const D2D1_RECT_F badge =
          RectF(rect.right - 74.0f, rect.top + 7.0f, rect.right - 14.0f, rect.top + 27.0f);
      FillRound(badge, 10.0f, Rgb(0x3D7BFF, 0.18f));
      Text(L"推荐", badge, fTiny_, kAccentLight, DWRITE_TEXT_ALIGNMENT_CENTER,
           DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    }
  }

  PaintButton("btn:modal:cancel", modalCancel_, L"取消", false);
  PaintButton("btn:modal:start", modalConfirm_, model.modalBusy ? L"启动中…" : L"启动会话", true,
              model.modalBusy);
}

void Ui::PaintStopModal(const UiModel& model) {
  Fill(RectF(0.0f, 0.0f, width_, height_), Rgb(0x000000, 0.62f));
  FillRound(modalPanel_, 18.0f, kPanel);
  StrokeRound(modalPanel_, 18.0f, Rgb(0xF87171, 0.35f));

  const float x0 = modalPanel_.left + 26.0f;
  const float x1 = modalPanel_.right - 26.0f;
  Text(L"结束会话", RectF(x0, modalPanel_.top + 24.0f, x1, modalPanel_.top + 54.0f), fH2_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(model.modalSessionLabel, RectF(x0, modalPanel_.top + 62.0f, x1, modalPanel_.top + 88.0f),
       fBody_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(L"结束后将按已用时长结算费用，且无法恢复。", RectF(x0, modalPanel_.top + 94.0f, x1,
                                                            modalPanel_.top + 116.0f),
       fSmall_, kMuted, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  PaintButton("btn:modal:cancel", modalStopCancel_, L"取消", false);

  if (model.modalBusy) {
    FillRound(modalStopConfirm_, 10.0f, Rgb(0x4A2A2E));
    Text(L"处理中…", modalStopConfirm_, fBodyBold_, kFaint, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  } else {
    const bool hovered = hover_ == "btn:modal:confirmStop";
    FillRoundGradient(modalStopConfirm_, 10.0f, hovered ? Rgb(0xF0595E) : Rgb(0xE5484D),
                      Rgb(0xB02F35));
    Text(L"确认结束", modalStopConfirm_, fBodyBold_, Rgb(0xFFFFFF),
         DWRITE_TEXT_ALIGNMENT_CENTER, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  }
}

void Ui::PaintWalletModal(const UiModel& model) {
  Fill(RectF(0.0f, 0.0f, width_, height_), Rgb(0x000000, 0.62f));
  FillRound(walletPanel_, 18.0f, kPanel);
  StrokeRound(walletPanel_, 18.0f, Rgb(0x3D7BFF, 0.35f));

  const float x0 = walletPanel_.left + 26.0f;
  const float x1 = walletPanel_.right - 26.0f;
  const float top = walletPanel_.top;

  Text(L"我的钱包", RectF(x0, top + 22.0f, x1, top + 52.0f), fH2_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(model.walletLoaded ? L"最近 50 条流水" : L"余额与流水",
       RectF(x1 - 260.0f, top + 24.0f, x1, top + 50.0f), fSmall_, kMuted,
       DWRITE_TEXT_ALIGNMENT_TRAILING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  Text(L"余额", RectF(x0, top + 60.0f, x0 + 44.0f, top + 98.0f), fSmall_, kMuted,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(model.balanceKnown ? FormatMoneyW(model.balanceCents) : L"--",
       RectF(x0 + 48.0f, top + 52.0f, x0 + 320.0f, top + 102.0f), fTitle_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  const std::wstring stats = L"冻结 " + FormatMoneyW(model.walletFrozenCents) + L" · 累计充值 " +
                             FormatMoneyW(model.walletTotalRechargeCents) + L" · 累计消费 " +
                             FormatMoneyW(model.walletTotalConsumeCents);
  Text(stats, RectF(x0, top + 106.0f, x1, top + 128.0f), fTiny_, kMuted,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  const WalletColumns cols = ComputeWalletColumns(walletList_);
  const float headTop = walletList_.top - 30.0f;
  auto head = [&](const wchar_t* text, float x, float width, bool rightAlign) {
    Text(text, RectF(x, headTop, x + width, headTop + 22.0f), fTiny_, kMuted,
         rightAlign ? DWRITE_TEXT_ALIGNMENT_TRAILING : DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  };
  head(L"类型", cols.type, 72.0f, false);
  head(L"金额", cols.amount, 118.0f, false);
  head(L"余额", cols.balance, 108.0f, false);
  head(L"备注", cols.remark, cols.remarkRight - cols.remark, false);
  // 时间列内容右对齐，表头跟随，避免表头与数值左右错位。
  head(L"时间", cols.time, cols.timeRight - cols.time, true);
  brush_->SetColor(Rgb(0xFFFFFF, 0.06f));
  target_->DrawLine(D2D1::Point2F(x0, headTop + 24.0f), D2D1::Point2F(x1, headTop + 24.0f),
                    brush_.Get(), 1.0f);

  target_->PushAxisAlignedClip(walletList_, D2D1_ANTIALIAS_MODE_PER_PRIMITIVE);
  for (size_t i = 0; i < model.walletTx.size() && i < walletRows_.size(); ++i) {
    const WalletTx& tx = model.walletTx[i];
    const D2D1_RECT_F rect = walletRows_[i];
    if (!IsVisibleRect(Intersect(rect, walletList_))) continue;
    Fill(rect, i % 2 == 0 ? Rgb(0x181E29) : Rgb(0x151A23));
    brush_->SetColor(Rgb(0xFFFFFF, 0.04f));
    target_->DrawLine(D2D1::Point2F(rect.left, rect.bottom - 0.5f),
                      D2D1::Point2F(rect.right, rect.bottom - 0.5f), brush_.Get(), 1.0f);

    Text(TxTypeLabel(tx.type), RectF(cols.type, rect.top, cols.type + 72.0f, rect.bottom),
         fSmall_, kText, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(TxAmountText(tx.amountCents),
         RectF(cols.amount, rect.top, cols.amount + 118.0f, rect.bottom), fBodyBold_,
         tx.amountCents >= 0 ? kSuccess : kDanger, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(FormatMoneyW(tx.balanceAfterCents),
         RectF(cols.balance, rect.top, cols.balance + 108.0f, rect.bottom), fSmall_, kMuted,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(tx.remark, RectF(cols.remark, rect.top, cols.remarkRight, rect.bottom), fSmall_, kMuted,
         DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
    Text(tx.time, RectF(cols.time, rect.top, cols.timeRight, rect.bottom), fTiny_, kFaint,
         DWRITE_TEXT_ALIGNMENT_TRAILING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  }
  target_->PopAxisAlignedClip();

  if (model.walletTx.empty()) {
    const bool failed = !model.walletError.empty();
    std::wstring message;
    if (model.walletBusy) {
      message = L"正在加载钱包…";
    } else if (failed) {
      message = model.walletError;
    } else if (!model.walletLoaded) {
      message = L"打开钱包后自动加载余额与流水";
    } else {
      message = L"暂无流水记录";
    }
    Text(message, walletList_, fBody_, failed ? kDanger : kMuted, DWRITE_TEXT_ALIGNMENT_CENTER,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  }
  Scrollbar(walletList_, walletContent_, scrollWallet_);

  PaintButton("btn:wallet:refresh", walletRefresh_, model.walletBusy ? L"刷新中…" : L"刷新", false,
              model.walletBusy);
  if (model.walletDemoRechargeOff) {
    // 控制面关闭演示充值：不画充值按钮，改为在页脚常驻说明。
    Text(L"演示充值已关闭",
         RectF(x0, walletRefresh_.top, walletRefresh_.left - 16.0f, walletRefresh_.bottom),
         fSmall_, kWarn, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  } else {
    PaintButton("btn:wallet:recharge", walletRecharge_,
                model.rechargeBusy ? L"充值中…" : L"演示充值", true, model.rechargeBusy);
  }
  PaintButton("btn:wallet:close", walletClose_, L"关闭", false);
}

void Ui::PaintRechargeModal(const UiModel& model) {
  // 在钱包遮罩之上再压一层，突出当前对话框。
  Fill(RectF(0.0f, 0.0f, width_, height_), Rgb(0x000000, 0.42f));
  FillRound(rechargePanel_, 16.0f, kPanel2);
  StrokeRound(rechargePanel_, 16.0f, Rgb(0x3D7BFF, 0.45f));

  const float x0 = rechargePanel_.left + 26.0f;
  const float x1 = rechargePanel_.right - 26.0f;
  const float top = rechargePanel_.top;
  Text(L"演示充值", RectF(x0, top + 22.0f, x1, top + 52.0f), fH2_, kText,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(L"金额单位：元，单次上限 ¥10000.00", RectF(x0, top + 56.0f, x1, top + 78.0f), fSmall_,
       kMuted, DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  Text(L"金额（元）", RectF(x0, top + 94.0f, x1, top + 114.0f), fTiny_, kMuted,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);

  PaintInput(model.rechargeEdit, rechargeField_,
             model.rechargeEdit != nullptr && model.rechargeEdit->focused, model.caretVisible);
  Text(L"充值实时到账，仅用于演示环境", RectF(x0, top + 168.0f, x1, top + 190.0f), fTiny_, kFaint,
       DWRITE_TEXT_ALIGNMENT_LEADING, DWRITE_PARAGRAPH_ALIGNMENT_CENTER);
  if (!model.rechargeError.empty()) {
    Text(model.rechargeError, rechargeErrorRect_, fSmall_, kDanger, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
  }

  PaintButton("btn:recharge:cancel", rechargeCancel_, L"取消", false, model.rechargeBusy);
  PaintButton("btn:recharge:confirm", rechargeConfirm_,
              model.rechargeBusy ? L"充值中…" : L"确认充值", true, model.rechargeBusy);
}

void Ui::PaintToasts(const UiModel& model) {
  float bottom = height_ - 20.0f;
  for (size_t i = model.toasts.size(); i > 0; --i) {
    const Toast& toast = model.toasts[i - 1];
    const float textWidth = Measure(toast.text, fSmall_.Get());
    const float width = std::min(560.0f, std::max(300.0f, textWidth + 64.0f));
    const float innerWidth = std::max(1.0f, width - 64.0f);
    int lines = static_cast<int>(std::ceil(textWidth / innerWidth));
    lines = std::min(3, std::max(1, lines));
    const float height = 22.0f + static_cast<float>(lines) * 17.0f;
    const D2D1_RECT_F rect = RectF(width_ - 20.0f - width, bottom - height, width_ - 20.0f, bottom);
    FillRound(rect, 10.0f, Rgb(0x1B2230, 0.97f));
    StrokeRound(rect, 10.0f, toast.error ? Rgb(0xF87171, 0.5f) : Rgb(0x3DDC97, 0.4f));
    FillRound(RectF(rect.left + 8.0f, rect.top + 10.0f, rect.left + 11.0f, rect.bottom - 10.0f),
              1.5f, toast.error ? kDanger : kSuccess);
    Text(toast.text, RectF(rect.left + 20.0f, rect.top + 5.0f, rect.right - 12.0f,
                           rect.bottom - 5.0f),
         fSmall_, toast.error ? Rgb(0xFFD9D9) : kText, DWRITE_TEXT_ALIGNMENT_LEADING,
         DWRITE_PARAGRAPH_ALIGNMENT_CENTER, true, false);
    bottom -= height + 8.0f;
  }
}

}  // namespace cg
