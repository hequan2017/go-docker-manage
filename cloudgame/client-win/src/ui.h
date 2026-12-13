// Direct2D + DirectWrite 界面：登录卡片、大厅（顶部栏 / 分类 / 3 列卡片 / 会话列表）、弹窗。
// 所有尺寸使用 DIP（96 DPI 逻辑像素），鼠标坐标由 App 换算后传入。
#pragma once

#include <windows.h>
#include <d2d1.h>
#include <dwrite.h>

#include <cstdint>
#include <map>
#include <string>
#include <vector>

#include "quality.h"
#include "util.h"

namespace cg {

// 单行输入框状态：文本 + 光标位置。当前版本不做选区，简单可靠。
struct EditState {
  std::wstring text;
  size_t caret = 0;
  bool password = false;
  bool focused = false;
  std::wstring placeholder;
  size_t maxLen = 128;

  void Insert(wchar_t ch);
  void Backspace();
  void DeleteForward();
  void MoveLeft(bool word = false);
  void MoveRight(bool word = false);
  void Home();
  void End();
  void SetText(const std::wstring& value);
};

enum class Page { Login, Lobby };
enum class LobbyTab { Games, Sessions };
enum class ModalKind { None, Quality, ConfirmStop, Wallet, Recharge };

struct GameCard {
  long long id = 0;
  std::wstring name;
  std::wstring category;
  std::wstring publisher;
  std::wstring cover;
  long long pricePerMinuteCents = 0;
};

struct SessionRow {
  long long id = 0;
  std::wstring sessionNo;
  std::wstring gameName;
  std::wstring status;   // 服务端原始状态
  std::wstring quality;  // 720p60 / 1080p60 / 2k60 / 2k144 / 4k60 / 4k144
  std::wstring lastError;
  long long usedSeconds = 0;
  long long billedCents = 0;
  long long pricePerMinuteCents = 0;
  long long liveExtraSeconds = 0;  // 心跳之后又过去的秒数，仅 running 时非 0
  long long lastHeartbeatEpoch = 0;  // UTC 秒，用于估算实时时长
};

// 钱包流水行（/api/wallet 的 transactions）。金额单位一律为分。
struct WalletTx {
  long long id = 0;
  std::wstring type;              // 服务端原始类型：recharge/consume/bonus/adjust
  long long amountCents = 0;      // 正数入账、负数扣费
  long long balanceAfterCents = 0;
  std::wstring remark;
  std::wstring time;              // 已格式化的展示时间（服务端时区）
};

struct Toast {
  std::wstring text;
  bool error = false;
  unsigned long long expireAt = 0;  // GetTickCount64 毫秒
};

// 由 App 每帧填充的视图模型；Ui 不持有业务状态。
struct UiModel {
  Page page = Page::Login;
  LobbyTab tab = LobbyTab::Games;
  ModalKind modal = ModalKind::None;

  bool busy = false;
  std::wstring busyText;

  // 登录页
  EditState* serverEdit = nullptr;
  EditState* userEdit = nullptr;
  EditState* passEdit = nullptr;
  EditState* nickEdit = nullptr;
  bool registerMode = false;
  std::wstring loginError;
  std::wstring loginInfo;

  // 大厅
  std::wstring nickname;
  std::wstring username;
  std::wstring role;
  long long balanceCents = 0;
  bool balanceKnown = false;
  std::vector<GameCard> games;
  std::vector<std::wstring> categories;  // 首项固定为“全部”
  std::wstring activeCategory;
  std::vector<SessionRow> sessions;
  std::wstring sessionsError;
  // 正在申请重连票据的会话 id（0 = 无请求），用于禁用“继续”按钮、避免重复点击。
  long long resumeSessionId = 0;

  // 钱包
  std::vector<WalletTx> walletTx;
  bool walletLoaded = false;
  bool walletDemoRechargeOff = false;  // 控制面关闭演示充值：隐藏充值按钮
  long long walletFrozenCents = 0;
  long long walletTotalRechargeCents = 0;
  long long walletTotalConsumeCents = 0;
  std::wstring walletError;
  bool walletBusy = false;
  EditState* rechargeEdit = nullptr;
  std::wstring rechargeError;
  bool rechargeBusy = false;

  // 弹窗
  long long modalGameId = 0;
  std::wstring modalGameName;
  std::wstring quality = kDefaultQuality;
  bool modalBusy = false;
  long long modalSessionId = 0;
  std::wstring modalSessionLabel;

  // 其它
  bool caretVisible = true;
  std::vector<Toast> toasts;
  std::wstring version;
};

class Ui {
 public:
  Ui();
  ~Ui();

  bool Init(HWND hwnd);
  void Shutdown();

  // 像素尺寸 + DPI 缩放（1.0 = 96 DPI），窗口尺寸变化时调用。
  void Resize(UINT pixelWidth, UINT pixelHeight, float dpiScale);

  // 计算布局（同时重建命中区域），绘制前必须调用。
  void Layout(const UiModel& model);
  void Paint(const UiModel& model);

  // 返回命中的动作 id（"" 表示空白）。
  std::string HitTest(float xDip, float yDip) const;
  void SetHover(const std::string& id);
  const std::string& hover() const { return hover_; }
  void SetPressed(const std::string& id) { pressed_ = id; }
  const std::string& pressed() const { return pressed_; }

  // 鼠标滚轮：返回是否发生滚动。
  bool Wheel(float xDip, float yDip, float delta);
  // 钱包流水列表滚轮（wallet 弹窗打开时由 App 单独调用，避免滚动背后的列表）。
  bool WheelWallet(float xDip, float yDip, float delta);
  void ResetScroll();
  void ResetWalletScroll();

  static bool IsEditId(const std::string& id);
  bool InputRect(const std::string& id, D2D1_RECT_F& out) const;
  size_t CaretIndexAt(const std::wstring& text, const D2D1_RECT_F& rect, float xDip) const;

  float dipWidth() const { return width_; }
  float dipHeight() const { return height_; }
  D2D1_RECT_F modalPanel() const { return modalPanel_; }

 private:
  struct Hit {
    std::string id;
    D2D1_RECT_F rect;
  };

  // 资源
  bool EnsureTarget();
  void ReleaseTarget();
  bool CreateFormats();
  void AddHit(const std::string& id, const D2D1_RECT_F& rect);

  // 绘制原语
  void Fill(const D2D1_RECT_F& rect, const D2D1_COLOR_F& color);
  void FillRound(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& color);
  void StrokeRound(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& color,
                   float width = 1.0f);
  void FillRoundGradient(const D2D1_RECT_F& rect, float radius, const D2D1_COLOR_F& top,
                         const D2D1_COLOR_F& bottom);
  // 用圆角矩形做遮罩填充渐变（用于卡片封面，只保留顶部圆角）。
  void FillGradientMasked(const D2D1_RECT_F& maskRect, float radius,
                          const D2D1_RECT_F& fillRect, const D2D1_COLOR_F& from,
                          const D2D1_COLOR_F& to, bool horizontal);
  void Text(const std::wstring& text, const D2D1_RECT_F& rect, IDWriteTextFormat* format,
            const D2D1_COLOR_F& color, DWRITE_TEXT_ALIGNMENT align = DWRITE_TEXT_ALIGNMENT_LEADING,
            DWRITE_PARAGRAPH_ALIGNMENT valign = DWRITE_PARAGRAPH_ALIGNMENT_CENTER,
            bool wrap = false, bool ellipsis = true);
  float Measure(const std::wstring& text, IDWriteTextFormat* format) const;
  IDWriteInlineObject* EllipsisSign(IDWriteTextFormat* format);
  void Scrollbar(const D2D1_RECT_F& view, float contentHeight, float scroll);
  bool WheelGames(float xDip, float yDip, float delta);
  bool WheelSessions(float xDip, float yDip, float delta);

  // 布局
  void LayoutLogin(const UiModel& model);
  void LayoutLobby(const UiModel& model);
  void LayoutGames(const UiModel& model);
  void LayoutSessions(const UiModel& model);
  void LayoutQualityModal(const UiModel& model);
  void LayoutStopModal(const UiModel& model);
  void LayoutWalletModal(const UiModel& model);
  void LayoutRechargeModal(const UiModel& model);

  // 绘制
  void PaintBackground();
  void PaintLogin(const UiModel& model);
  void PaintLobby(const UiModel& model);
  void PaintTopBar(const UiModel& model);
  void PaintGames(const UiModel& model);
  void PaintSessions(const UiModel& model);
  void PaintQualityModal(const UiModel& model);
  void PaintStopModal(const UiModel& model);
  void PaintWalletModal(const UiModel& model);
  void PaintRechargeModal(const UiModel& model);
  void PaintToasts(const UiModel& model);
  void PaintInput(const EditState* edit, const D2D1_RECT_F& rect, bool focused,
                  bool caretVisible);
  void PaintButton(const std::string& id, const D2D1_RECT_F& rect, const std::wstring& label,
                   bool primary, bool disabled = false);
  void PaintChip(const std::string& id, const D2D1_RECT_F& rect, const std::wstring& label,
                 bool active);

  HWND hwnd_ = nullptr;
  Com<ID2D1Factory> d2d_;
  Com<IDWriteFactory> dwrite_;
  Com<ID2D1HwndRenderTarget> target_;
  Com<ID2D1SolidColorBrush> brush_;
  Com<IDWriteTextFormat> fTitle_;
  Com<IDWriteTextFormat> fH2_;
  Com<IDWriteTextFormat> fBody_;
  Com<IDWriteTextFormat> fBodyBold_;
  Com<IDWriteTextFormat> fSmall_;
  Com<IDWriteTextFormat> fTiny_;
  Com<IDWriteTextFormat> fCardName_;
  Com<IDWriteTextFormat> fHero_;
  std::map<IDWriteTextFormat*, Com<IDWriteInlineObject>> ellipsis_;
  Com<ID2D1Layer> layer_;

  float scale_ = 1.0f;   // 像素 / DIP
  float width_ = 0.0f;   // DIP
  float height_ = 0.0f;  // DIP
  UINT pixelWidth_ = 0;
  UINT pixelHeight_ = 0;

  std::vector<Hit> hits_;
  LobbyTab tab_ = LobbyTab::Games;
  std::string hover_;
  std::string pressed_;

  // 滚动
  float scrollGames_ = 0.0f;
  float scrollSessions_ = 0.0f;
  float scrollWallet_ = 0.0f;
  float gamesContent_ = 0.0f;
  float sessionsContent_ = 0.0f;
  float walletContent_ = 0.0f;
  D2D1_RECT_F gamesView_{};
  D2D1_RECT_F sessionsView_{};
  D2D1_RECT_F sessionList_{};
  D2D1_RECT_F walletList_{};

  // 登录页几何
  D2D1_RECT_F loginCard_{};
  D2D1_RECT_F serverField_{};
  D2D1_RECT_F userField_{};
  D2D1_RECT_F passField_{};
  D2D1_RECT_F nickField_{};
  D2D1_RECT_F loginBtn_{};
  D2D1_RECT_F toggleBtn_{};
  D2D1_RECT_F loginErrorRect_{};

  // 大厅几何
  D2D1_RECT_F topBar_{};
  D2D1_RECT_F tabGames_{};
  D2D1_RECT_F tabSessions_{};
  D2D1_RECT_F refreshBtn_{};
  D2D1_RECT_F logoutBtn_{};
  D2D1_RECT_F balancePill_{};
  D2D1_RECT_F busyRect_{};
  std::vector<D2D1_RECT_F> chipRects_;

  // 卡片：与可见游戏一一对应
  std::vector<const GameCard*> visibleGames_;
  std::vector<D2D1_RECT_F> cardRects_;

  // 会话表
  std::vector<D2D1_RECT_F> sessionRows_;
  std::vector<D2D1_RECT_F> sessionResumeRects_;
  std::vector<D2D1_RECT_F> sessionStopRects_;

  // 弹窗几何
  D2D1_RECT_F modalPanel_{};
  std::vector<D2D1_RECT_F> qualityRects_;
  D2D1_RECT_F modalCancel_{};
  D2D1_RECT_F modalConfirm_{};
  D2D1_RECT_F modalStopCancel_{};
  D2D1_RECT_F modalStopConfirm_{};

  // 钱包弹窗几何
  D2D1_RECT_F walletPanel_{};
  std::vector<D2D1_RECT_F> walletRows_;
  D2D1_RECT_F walletRefresh_{};
  D2D1_RECT_F walletRecharge_{};
  D2D1_RECT_F walletClose_{};

  // 充值对话框几何
  D2D1_RECT_F rechargePanel_{};
  D2D1_RECT_F rechargeField_{};
  D2D1_RECT_F rechargeErrorRect_{};
  D2D1_RECT_F rechargeCancel_{};
  D2D1_RECT_F rechargeConfirm_{};
};

}  // namespace cg
