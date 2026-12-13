// 应用主逻辑：窗口与消息循环、登录/注册、大厅数据、会话启动与播放器拉起。
#pragma once

#include <windows.h>

#include <initializer_list>
#include <string>
#include <vector>

#include "api.h"
#include "config.h"
#include "json.h"
#include "ui.h"

namespace cg {

class App {
 public:
  App();
  ~App();

  bool Init(HINSTANCE instance);
  int Run();

 private:
  // 统一的接口返回解析结果。
  struct Reply {
    bool ok = false;
    int status = 0;
    std::wstring message;
    json::Value data;
  };

  static LRESULT CALLBACK WndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp);
  LRESULT HandleMessage(UINT msg, WPARAM wp, LPARAM lp);

  bool CreateMainWindow();
  void OnPaint();
  void OnResize(int pixelWidth, int pixelHeight);
  void OnTimer(UINT_PTR id);
  void OnWheel(float xDip, float yDip, float delta);
  void OnMouseMove(float xDip, float yDip);
  void OnMouseLeave();
  void OnLeftDown(float xDip, float yDip);
  void OnLeftUp(float xDip, float yDip);
  void OnChar(wchar_t ch);
  void OnKeyDown(WPARAM key);
  void OnAction(const std::string& id);
  void OnCursor();
  bool HandleEditKey(WPARAM key);

  // 文本输入与焦点
  EditState* EditById(const std::string& id);
  EditState* FocusedEdit();
  void FocusEdit(const std::string& id);
  std::vector<std::string> TabOrder() const;
  void CycleFocus(bool backward);

  // 认证
  void SubmitAuth();
  void PostLogin(const std::wstring& user, const std::wstring& password);
  void PostRegister(const std::wstring& user, const std::wstring& password,
                    const std::wstring& nickname);
  void EnterLobby(const json::Value& user);
  void LoadMe(bool boot);
  void DoLogout(const std::wstring& reason, bool expired);

  // 大厅数据
  void LoadGames();
  void LoadSessions();
  void RefreshAll();
  void ParseGames(const json::Value& data);
  void ParseSessions(const json::Value& data);

  // 钱包：余额 + 最近 50 条流水 + 演示充值
  void OpenWalletModal();
  void LoadWallet();
  void ParseWallet(const json::Value& data);
  void ProbeDemoRecharge();
  void OpenRechargeModal();
  void BackFromRecharge();
  void SubmitRecharge();
  void ClearWallet();

  // 会话
  void OpenQualityModal(const GameCard& game);
  void CloseModal();
  void StartSession(long long gameId, const std::wstring& quality);
  void StopSession(long long sessionId);
  // 播放器关闭后重新进入 running 会话：POST /ticket 换新令牌，再用同一套参数拉起播放器。
  void ResumeSession(long long sessionId);

  // sessionId 用于把控制面心跳参数（--control/--control-token/--session-id）透传给播放器。
  bool LaunchPlayer(const std::wstring& wsUrl, const std::wstring& sessionNo,
                    const std::wstring& token, long long sessionId, std::wstring& fullCommand);

  // 辅助
  Reply Decode(const HttpResponse& response) const;
  static std::vector<const json::Value*> ExtractList(const json::Value& data,
                                                     std::initializer_list<const char*> keys);
  static std::wstring StatusMessage(int status);
  void SyncModel();
  void UpdateBusy();
  void ShowToast(const std::wstring& text, bool error);
  void TickToasts();
  void Invalidate();
  void SaveConfig();
  void NewGeneration();

  HINSTANCE instance_ = nullptr;
  HWND hwnd_ = nullptr;
  Config config_;
  ApiClient api_;
  Ui ui_;
  UiModel model_;
  EditState serverEdit_;
  EditState userEdit_;
  EditState passEdit_;
  EditState nickEdit_;
  EditState rechargeEdit_;

  // 页面状态
  Page page_ = Page::Login;
  LobbyTab tab_ = LobbyTab::Games;
  ModalKind modal_ = ModalKind::None;
  bool registerMode_ = false;
  std::wstring loginError_;
  std::wstring loginInfo_;

  // 账户与数据
  std::wstring nickname_;
  std::wstring username_;
  std::wstring role_;
  long long balanceCents_ = 0;
  bool balanceKnown_ = false;
  std::vector<GameCard> games_;
  std::vector<std::wstring> categories_;
  std::wstring activeCategory_ = L"全部";
  std::vector<SessionRow> sessions_;
  std::wstring sessionsError_;

  // 钱包缓存：退出登录时与余额一起清空
  std::vector<WalletTx> walletTx_;
  bool walletLoaded_ = false;
  std::wstring walletError_;
  long long walletFrozenCents_ = 0;
  long long walletTotalRechargeCents_ = 0;
  long long walletTotalConsumeCents_ = 0;
  // 控制面是否开放演示充值：钱包接口不返回该开关，首次打开钱包时探测一次。
  bool demoRechargeKnown_ = false;
  bool demoRechargeOff_ = false;
  std::wstring rechargeError_;

  // 弹窗
  long long modalGameId_ = 0;
  std::wstring modalGameName_;
  std::wstring quality_ = kDefaultQuality;
  long long modalSessionId_ = 0;
  std::wstring modalSessionLabel_;

  std::vector<Toast> toasts_;
  std::string hoverId_;
  std::string pressedId_;
  std::string focusId_;

  bool busy_ = false;
  bool modalBusy_ = false;
  std::wstring busyText_;
  bool inflightAuth_ = false;
  bool inflightMe_ = false;
  bool inflightGames_ = false;
  bool inflightSessions_ = false;
  bool inflightCreate_ = false;
  bool inflightStop_ = false;
  bool inflightWallet_ = false;
  bool inflightRecharge_ = false;
  bool inflightProbe_ = false;
  // 正在申请重连票据的会话 id（0 = 空闲）。同时作为“继续”按钮的禁用条件。
  long long resumeSessionId_ = 0;
  bool booting_ = false;
  unsigned long long generation_ = 0;
  unsigned long long nextSessionsPoll_ = 0;
  bool caretVisible_ = true;
  float dpiScale_ = 1.0f;
  std::wstring version_ = L"0.1.0";
};

}  // namespace cg
