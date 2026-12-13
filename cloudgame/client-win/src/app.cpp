#include "app.h"

#include "quality.h"

#include <windowsx.h>

#include <algorithm>
#include <cmath>
#include <cstdlib>
#include <cstring>
#include <cwchar>

namespace cg {
namespace {

constexpr wchar_t kWindowClass[] = L"CGClientWindow";
constexpr int kTimerCaret = 1;
constexpr int kTimerTick = 2;
constexpr float kMinWidthDip = 1024.0f;
constexpr float kMinHeightDip = 720.0f;
constexpr size_t kMaxToasts = 4;
// 创建会话要等节点分配虚拟机并在 guest 内拉起 agent（节点代理默认超时 5s + 拉起 15s），
// 因此单独放宽接收超时，避免服务端已建好会话而客户端误报失败。
constexpr int kCreateSessionTimeoutMs = 35000;

struct UserInfo {
  std::wstring username;
  std::wstring nickname;
  std::wstring role;
  long long balanceCents = 0;
  bool hasBalance = false;
};

bool HasPrefix(const std::string& text, const char* prefix) {
  return text.compare(0, std::strlen(prefix), prefix) == 0;
}

// 用户名规则与控制面一致：3-32 位字母、数字或下划线。
bool IsValidUsername(const std::wstring& name) {
  if (name.size() < 3 || name.size() > 32) return false;
  for (wchar_t c : name) {
    const bool ok = (c >= L'a' && c <= L'z') || (c >= L'A' && c <= L'Z') ||
                    (c >= L'0' && c <= L'9') || c == L'_';
    if (!ok) return false;
  }
  return true;
}

// UTF-16 码点数量（代理对算一个），用于与控制面的“字符数”校验对齐。
size_t RuneCount(const std::wstring& text) {
  size_t count = 0;
  for (size_t i = 0; i < text.size(); ++i) {
    if (text[i] >= 0xD800 && text[i] <= 0xDBFF && i + 1 < text.size() && text[i + 1] >= 0xDC00 &&
        text[i + 1] <= 0xDFFF) {
      ++i;
    }
    ++count;
  }
  return count;
}

long long ParseId(const std::wstring& text) {
  if (text.empty()) return 0;
  wchar_t* end = nullptr;
  long long value = wcstoll(text.c_str(), &end, 10);
  if (end == text.c_str()) return 0;
  return value;
}

bool ParseUserValue(const json::Value& value, UserInfo& out) {
  if (!value.IsObject()) return false;
  out.username = ToWide(value.GetString("username"));
  out.nickname = ToWide(value.GetString("nickname"));
  out.role = ToWide(value.GetString("role"));
  const json::Value* balance = value.Find("balanceCents");
  if (balance && balance->IsNumber()) {
    out.balanceCents = balance->AsInt64(0);
    out.hasBalance = true;
  }
  return !out.username.empty() || out.hasBalance;
}

// 档位校验统一走 quality.h，避免 UI/配置/启动三处各写一份列表。
bool IsAllowedQuality(const std::wstring& quality) {
  return IsSupportedQuality(quality);
}

float SystemDpiScale() {
  HDC dc = GetDC(nullptr);
  if (!dc) return 1.0f;
  const int dpi = GetDeviceCaps(dc, LOGPIXELSX);
  ReleaseDC(nullptr, dc);
  return dpi > 0 ? static_cast<float>(dpi) / 96.0f : 1.0f;
}

float QueryDpiScale(HWND hwnd) {
  using GetDpiForWindowFn = UINT(WINAPI*)(HWND);
  static GetDpiForWindowFn fn = reinterpret_cast<GetDpiForWindowFn>(
      GetProcAddress(GetModuleHandleW(L"user32.dll"), "GetDpiForWindow"));
  if (fn) {
    const UINT dpi = fn(hwnd);
    if (dpi > 0) return static_cast<float>(dpi) / 96.0f;
  }
  HDC dc = GetDC(hwnd);
  if (!dc) return 1.0f;
  const int dpi = GetDeviceCaps(dc, LOGPIXELSX);
  ReleaseDC(hwnd, dc);
  return dpi > 0 ? static_cast<float>(dpi) / 96.0f : 1.0f;
}

}  // namespace

App::App() = default;

App::~App() {
  api_.Shutdown();
  api_.ClearHandlers();
  ui_.Shutdown();
}

bool App::Init(HINSTANCE instance) {
  instance_ = instance;
  config_.Load();
  quality_ = config_.quality;
  if (!IsAllowedQuality(quality_)) quality_ = kDefaultQuality;

  serverEdit_.placeholder = L"http://127.0.0.1:8090";
  serverEdit_.maxLen = 256;
  userEdit_.placeholder = L"请输入账号";
  userEdit_.maxLen = 64;
  passEdit_.placeholder = L"请输入密码";
  passEdit_.maxLen = 64;
  passEdit_.password = true;
  nickEdit_.placeholder = L"昵称，可留空";
  nickEdit_.maxLen = 64;

  serverEdit_.SetText(config_.serverUrl);
  userEdit_.SetText(config_.lastUsername);

  api_.SetBase(config_.serverUrl);
  api_.SetToken(config_.token);

  if (!CreateMainWindow()) return false;
  if (!ui_.Init(hwnd_)) {
    MessageBoxW(hwnd_, L"Direct2D / DirectWrite 初始化失败，无法绘制界面。", L"启动失败",
                MB_OK | MB_ICONERROR);
    DestroyWindow(hwnd_);
    hwnd_ = nullptr;
    return false;
  }
  dpiScale_ = QueryDpiScale(hwnd_);
  RECT rc{};
  GetClientRect(hwnd_, &rc);
  ui_.Resize(static_cast<UINT>(rc.right - rc.left), static_cast<UINT>(rc.bottom - rc.top),
             dpiScale_);
  api_.SetWindow(hwnd_);

  SetTimer(hwnd_, kTimerCaret, 500, nullptr);
  SetTimer(hwnd_, kTimerTick, 1000, nullptr);

  if (!config_.token.empty()) {
    booting_ = true;
    loginInfo_ = L"正在验证登录状态…";
    LoadMe(true);
  }
  UpdateBusy();
  return true;
}

bool App::CreateMainWindow() {
  WNDCLASSEXW wc{};
  wc.cbSize = sizeof(wc);
  wc.style = CS_HREDRAW | CS_VREDRAW;
  wc.lpfnWndProc = &App::WndProc;
  wc.hInstance = instance_;
  wc.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  wc.hIcon = LoadIconW(nullptr, IDI_APPLICATION);
  wc.hbrBackground = nullptr;
  wc.lpszClassName = kWindowClass;
  RegisterClassExW(&wc);

  // 以 DIP 为目标尺寸创建（默认 1280x800），再换算成当前系统 DPI 的像素。
  const float systemScale = SystemDpiScale();
  RECT work{};
  SystemParametersInfoW(SPI_GETWORKAREA, 0, &work, 0);
  const int workWidth = work.right - work.left;
  const int workHeight = work.bottom - work.top;

  RECT rc = {0, 0, static_cast<LONG>(1280.0f * systemScale),
             static_cast<LONG>(800.0f * systemScale)};
  AdjustWindowRectEx(&rc, WS_OVERLAPPEDWINDOW, FALSE, 0);
  int width = rc.right - rc.left;
  int height = rc.bottom - rc.top;
  if (workWidth > 0 && width > workWidth) width = workWidth;
  if (workHeight > 0 && height > workHeight) height = workHeight;

  int x = work.left + (workWidth - width) / 2;
  int y = work.top + (workHeight - height) / 2;
  if (x < work.left) x = work.left;
  if (y < work.top) y = work.top;

  hwnd_ = CreateWindowExW(0, kWindowClass, L"CG 云游戏客户端", WS_OVERLAPPEDWINDOW, x, y, width,
                         height, nullptr, nullptr, instance_, this);
  if (!hwnd_) return false;
  ShowWindow(hwnd_, SW_SHOW);
  UpdateWindow(hwnd_);
  return true;
}

int App::Run() {
  MSG msg{};
  while (GetMessageW(&msg, nullptr, 0, 0) > 0) {
    TranslateMessage(&msg);
    DispatchMessageW(&msg);
  }
  api_.Shutdown();
  api_.ClearHandlers();
  if (hwnd_) {
    KillTimer(hwnd_, kTimerCaret);
    KillTimer(hwnd_, kTimerTick);
  }
  ui_.Shutdown();
  return static_cast<int>(msg.wParam);
}

LRESULT CALLBACK App::WndProc(HWND hwnd, UINT msg, WPARAM wp, LPARAM lp) {
  if (msg == WM_NCCREATE) {
    auto* cs = reinterpret_cast<CREATESTRUCTW*>(lp);
    SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(cs->lpCreateParams));
  }
  auto* app = reinterpret_cast<App*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  if (msg == WM_NCDESTROY) {
    const LRESULT result = DefWindowProcW(hwnd, msg, wp, lp);
    SetWindowLongPtrW(hwnd, GWLP_USERDATA, 0);
    return result;
  }
  if (app) return app->HandleMessage(msg, wp, lp);
  return DefWindowProcW(hwnd, msg, wp, lp);
}

LRESULT App::HandleMessage(UINT msg, WPARAM wp, LPARAM lp) {
  switch (msg) {
    case WM_PAINT:
      OnPaint();
      return 0;
    case WM_SIZE:
      if (wp != SIZE_MINIMIZED) OnResize(LOWORD(lp), HIWORD(lp));
      return 0;
    case WM_DPICHANGED: {
      dpiScale_ = QueryDpiScale(hwnd_);
      RECT* suggested = reinterpret_cast<RECT*>(lp);
      if (suggested) {
        SetWindowPos(hwnd_, nullptr, suggested->left, suggested->top,
                     suggested->right - suggested->left, suggested->bottom - suggested->top,
                     SWP_NOZORDER | SWP_NOACTIVATE);
      }
      RECT rc{};
      GetClientRect(hwnd_, &rc);
      OnResize(rc.right, rc.bottom);
      return 0;
    }
    case WM_ERASEBKGND:
      return 1;
    case WM_MOUSEMOVE:
      OnMouseMove(static_cast<float>(GET_X_LPARAM(lp)) / dpiScale_,
                  static_cast<float>(GET_Y_LPARAM(lp)) / dpiScale_);
      return 0;
    case WM_MOUSELEAVE:
      OnMouseLeave();
      return 0;
    case WM_LBUTTONDOWN:
      SetFocus(hwnd_);
      SetCapture(hwnd_);
      OnLeftDown(static_cast<float>(GET_X_LPARAM(lp)) / dpiScale_,
                 static_cast<float>(GET_Y_LPARAM(lp)) / dpiScale_);
      return 0;
    case WM_LBUTTONUP:
      OnLeftUp(static_cast<float>(GET_X_LPARAM(lp)) / dpiScale_,
               static_cast<float>(GET_Y_LPARAM(lp)) / dpiScale_);
      ReleaseCapture();
      return 0;
    case WM_CAPTURECHANGED:
      pressedId_.clear();
      ui_.SetPressed(std::string());
      return 0;
    case WM_MOUSEWHEEL: {
      POINT pt{GET_X_LPARAM(lp), GET_Y_LPARAM(lp)};
      ScreenToClient(hwnd_, &pt);
      OnWheel(static_cast<float>(pt.x) / dpiScale_, static_cast<float>(pt.y) / dpiScale_,
              static_cast<float>(GET_WHEEL_DELTA_WPARAM(wp)));
      return 0;
    }
    case WM_CHAR:
      OnChar(static_cast<wchar_t>(wp));
      return 0;
    case WM_KEYDOWN:
      OnKeyDown(wp);
      return 0;
    case WM_TIMER:
      OnTimer(wp);
      return 0;
    case WM_SETFOCUS:
      caretVisible_ = true;
      Invalidate();
      return 0;
    case WM_KILLFOCUS:
      caretVisible_ = false;
      Invalidate();
      return 0;
    case WM_SETCURSOR:
      if (LOWORD(lp) == HTCLIENT) {
        OnCursor();
        return TRUE;
      }
      break;
    case WM_GETMINMAXINFO: {
      auto* info = reinterpret_cast<MINMAXINFO*>(lp);
      RECT work{};
      SystemParametersInfoW(SPI_GETWORKAREA, 0, &work, 0);
      LONG minWidth = static_cast<LONG>(kMinWidthDip * dpiScale_);
      LONG minHeight = static_cast<LONG>(kMinHeightDip * dpiScale_);
      // 小屏（如 1366x768）上不能把窗口锁死到屏幕外。
      if (work.right > work.left) minWidth = std::min(minWidth, work.right - work.left);
      if (work.bottom > work.top) minHeight = std::min(minHeight, work.bottom - work.top);
      info->ptMinTrackSize.x = minWidth;
      info->ptMinTrackSize.y = minHeight;
      return 0;
    }
    case ApiClient::kResultMessage:
      api_.HandleResult(wp);
      SyncModel();
      Invalidate();
      return 0;
    case WM_CLOSE:
      DestroyWindow(hwnd_);
      return 0;
    case WM_DESTROY:
      KillTimer(hwnd_, kTimerCaret);
      KillTimer(hwnd_, kTimerTick);
      api_.SetWindow(nullptr);
      hwnd_ = nullptr;
      PostQuitMessage(0);
      return 0;
    default:
      break;
  }
  return DefWindowProcW(hwnd_, msg, wp, lp);
}

void App::OnPaint() {
  PAINTSTRUCT ps{};
  HDC dc = BeginPaint(hwnd_, &ps);
  (void)dc;
  SyncModel();
  ui_.Paint(model_);
  EndPaint(hwnd_, &ps);
}

void App::OnResize(int pixelWidth, int pixelHeight) {
  if (pixelWidth <= 0 || pixelHeight <= 0) return;
  dpiScale_ = QueryDpiScale(hwnd_);
  ui_.Resize(static_cast<UINT>(pixelWidth), static_cast<UINT>(pixelHeight), dpiScale_);
  SyncModel();
  Invalidate();
}

void App::OnTimer(UINT_PTR id) {
  if (id == kTimerCaret) {
    if (FocusedEdit() != nullptr && GetFocus() == hwnd_) {
      caretVisible_ = !caretVisible_;
      Invalidate();
    } else if (!caretVisible_) {
      caretVisible_ = true;
      Invalidate();
    }
    return;
  }
  if (id == kTimerTick) {
    TickToasts();
    if (page_ == Page::Lobby) {
      const unsigned long long now = GetTickCount64();
      if (tab_ == LobbyTab::Sessions && !inflightSessions_ && !inflightCreate_ &&
          now >= nextSessionsPoll_) {
        LoadSessions();
      }
      bool hasRunning = false;
      for (const auto& row : sessions_) {
        if (row.status == L"running" || row.status == L"creating") {
          hasRunning = true;
          break;
        }
      }
      if (hasRunning) Invalidate();
    }
  }
}

void App::OnWheel(float xDip, float yDip, float delta) {
  if (modal_ != ModalKind::None) return;  // 弹窗打开时禁止滚动背后的列表
  SyncModel();
  ui_.Layout(model_);
  if (ui_.Wheel(xDip, yDip, delta)) Invalidate();
}

void App::OnMouseMove(float xDip, float yDip) {
  SyncModel();
  ui_.Layout(model_);
  const std::string id = ui_.HitTest(xDip, yDip);
  if (id != hoverId_) {
    hoverId_ = id;
    ui_.SetHover(id);
    Invalidate();
  }
  TRACKMOUSEEVENT track{};
  track.cbSize = sizeof(track);
  track.dwFlags = TME_LEAVE;
  track.hwndTrack = hwnd_;
  TrackMouseEvent(&track);
}

void App::OnMouseLeave() {
  if (hoverId_.empty()) return;
  hoverId_.clear();
  ui_.SetHover(std::string());
  Invalidate();
}

void App::OnLeftDown(float xDip, float yDip) {
  SyncModel();
  ui_.Layout(model_);
  const std::string id = ui_.HitTest(xDip, yDip);

  if (modal_ != ModalKind::None) {
    const D2D1_RECT_F panel = ui_.modalPanel();
    const bool insidePanel =
        xDip >= panel.left && xDip <= panel.right && yDip >= panel.top && yDip <= panel.bottom;
    if (id.empty() && !insidePanel) {
      if (!modalBusy_) CloseModal();
      return;
    }
    if (id.empty()) return;
    pressedId_ = id;
    ui_.SetPressed(id);
    Invalidate();
    return;
  }

  if (Ui::IsEditId(id)) {
    FocusEdit(id);
    EditState* edit = EditById(id);
    D2D1_RECT_F rect{};
    if (edit && ui_.InputRect(id, rect)) {
      const std::wstring shown =
          edit->password ? std::wstring(edit->text.size(), L'•') : edit->text;
      edit->caret = ui_.CaretIndexAt(shown, rect, xDip);
    }
    caretVisible_ = true;
    pressedId_.clear();
    ui_.SetPressed(std::string());
  } else {
    FocusEdit(std::string());
    pressedId_ = id;
    ui_.SetPressed(id);
  }
  Invalidate();
}

void App::OnLeftUp(float xDip, float yDip) {
  SyncModel();
  ui_.Layout(model_);
  const std::string id = ui_.HitTest(xDip, yDip);
  const std::string pressed = pressedId_;
  pressedId_.clear();
  ui_.SetPressed(std::string());
  if (!pressed.empty() && id == pressed) {
    OnAction(id);
  }
  Invalidate();
}

void App::OnChar(wchar_t ch) {
  if (modal_ != ModalKind::None) return;
  if (ch < 32 || ch == 127) return;
  EditState* edit = FocusedEdit();
  if (!edit) return;
  edit->Insert(ch);
  caretVisible_ = true;
  Invalidate();
}

void App::OnKeyDown(WPARAM key) {
  if (modal_ != ModalKind::None) {
    if (modalBusy_) return;  // 请求进行中不允许取消，避免误以为没提交
    if (key == VK_ESCAPE) {
      CloseModal();
    } else if (key == VK_RETURN) {
      OnAction(modal_ == ModalKind::Quality ? "btn:modal:start" : "btn:modal:confirmStop");
    }
    return;
  }
  if (key == VK_TAB) {
    CycleFocus((GetKeyState(VK_SHIFT) & 0x8000) != 0);
    return;
  }
  if (key == VK_RETURN) {
    if (page_ == Page::Login) SubmitAuth();
    return;
  }
  if (key == VK_F5) {
    if (page_ == Page::Lobby) RefreshAll();
    return;
  }
  EditState* edit = FocusedEdit();
  if (!edit) return;
  const bool ctrl = (GetKeyState(VK_CONTROL) & 0x8000) != 0;
  switch (key) {
    case VK_BACK:
      edit->Backspace();
      break;
    case VK_DELETE:
      edit->DeleteForward();
      break;
    case VK_LEFT:
      edit->MoveLeft(ctrl);
      break;
    case VK_RIGHT:
      edit->MoveRight(ctrl);
      break;
    case VK_HOME:
      edit->Home();
      break;
    case VK_END:
      edit->End();
      break;
    default:
      return;
  }
  caretVisible_ = true;
  Invalidate();
}

void App::OnCursor() {
  POINT pt{};
  if (!GetCursorPos(&pt)) return;
  ScreenToClient(hwnd_, &pt);
  SyncModel();
  ui_.Layout(model_);
  const std::string id = ui_.HitTest(static_cast<float>(pt.x) / dpiScale_,
                                     static_cast<float>(pt.y) / dpiScale_);
  LPWSTR cursor = IDC_ARROW;
  if (Ui::IsEditId(id)) {
    cursor = IDC_IBEAM;
  } else if (!id.empty()) {
    cursor = IDC_HAND;
  }
  SetCursor(LoadCursorW(nullptr, cursor));
}

void App::OnAction(const std::string& id) {
  if (id == "btn:login") {
    SubmitAuth();
  } else if (id == "btn:toggle") {
    registerMode_ = !registerMode_;
    loginError_.clear();
    loginInfo_.clear();
    // 切到注册模式时焦点应落在账号（不是最后的昵称），避免用户以为可以立即输入昵称。
    FocusEdit("input:user");
    Invalidate();
  } else if (id == "btn:tab:games") {
    tab_ = LobbyTab::Games;
    ui_.ResetScroll();
    Invalidate();
  } else if (id == "btn:tab:sessions") {
    tab_ = LobbyTab::Sessions;
    ui_.ResetScroll();
    LoadSessions();
    Invalidate();
  } else if (id == "btn:refresh") {
    RefreshAll();
  } else if (id == "btn:logout") {
    DoLogout(L"已退出登录", false);
  } else if (HasPrefix(id, "btn:filter:")) {
    activeCategory_ = ToWide(id.substr(std::strlen("btn:filter:")));
    ui_.ResetScroll();
    Invalidate();
  } else if (HasPrefix(id, "btn:game:")) {
    const long long gameId = ParseId(ToWide(id.substr(std::strlen("btn:game:"))));
    for (const auto& game : games_) {
      if (game.id == gameId) {
        OpenQualityModal(game);
        break;
      }
    }
  } else if (HasPrefix(id, "btn:quality:")) {
    const std::wstring quality = ToWide(id.substr(std::strlen("btn:quality:")));
    if (IsAllowedQuality(quality)) {
      quality_ = quality;
      Invalidate();
    }
  } else if (id == "btn:modal:cancel") {
    CloseModal();
  } else if (id == "btn:modal:start") {
    if (modal_ == ModalKind::Quality && !inflightCreate_) {
      StartSession(modalGameId_, quality_);
    }
  } else if (id == "btn:modal:confirmStop") {
    if (modal_ == ModalKind::ConfirmStop && !inflightStop_) {
      StopSession(modalSessionId_);
    }
  } else if (HasPrefix(id, "btn:stop:")) {
    const long long sessionId = ParseId(ToWide(id.substr(std::strlen("btn:stop:"))));
    for (const auto& row : sessions_) {
      if (row.id == sessionId) {
        modal_ = ModalKind::ConfirmStop;
        modalSessionId_ = row.id;
        modalSessionLabel_ = row.sessionNo + (row.gameName.empty() ? L"" : L" · " + row.gameName);
        Invalidate();
        break;
      }
    }
  }
}

EditState* App::EditById(const std::string& id) {
  if (id == "input:server") return &serverEdit_;
  if (id == "input:user") return &userEdit_;
  if (id == "input:pass") return &passEdit_;
  if (id == "input:nick") return &nickEdit_;
  return nullptr;
}

EditState* App::FocusedEdit() {
  return EditById(focusId_);
}

void App::FocusEdit(const std::string& id) {
  focusId_ = id;
  serverEdit_.focused = (id == "input:server");
  userEdit_.focused = (id == "input:user");
  passEdit_.focused = (id == "input:pass");
  nickEdit_.focused = (id == "input:nick");
}

std::vector<std::string> App::TabOrder() const {
  if (page_ != Page::Login) return {};
  std::vector<std::string> order = {"input:server", "input:user", "input:pass"};
  if (registerMode_) order.push_back("input:nick");
  return order;
}

void App::CycleFocus(bool backward) {
  const std::vector<std::string> order = TabOrder();
  if (order.empty()) return;
  size_t index = 0;
  bool found = false;
  for (size_t i = 0; i < order.size(); ++i) {
    if (order[i] == focusId_) {
      index = i;
      found = true;
      break;
    }
  }
  size_t next = 0;
  if (!found) {
    next = backward ? order.size() - 1 : 0;
  } else if (backward) {
    next = (index + order.size() - 1) % order.size();
  } else {
    next = (index + 1) % order.size();
  }
  FocusEdit(order[next]);
  if (EditState* edit = FocusedEdit()) edit->End();
  caretVisible_ = true;
  Invalidate();
}

// ---------------- 认证与网络 ----------------

void App::SubmitAuth() {
  if (inflightAuth_) return;
  config_.serverUrl = TrimW(serverEdit_.text);
  config_.NormalizeServerUrl();
  serverEdit_.SetText(config_.serverUrl);
  serverEdit_.End();
  SaveConfig();  // 先保存地址，登录失败也不必下次重填

  const std::wstring user = TrimW(userEdit_.text);
  const std::wstring password = passEdit_.text;
  if (user.empty()) {
    loginError_ = L"请输入账号";
    Invalidate();
    return;
  }
  // 规则与控制面保持一致：注册要求 3-32 位字母/数字/下划线 + 6-64 位密码；
  // 登录只要求非空（老账号/管理员可能是历史密码），最终以服务端校验为准。
  if (registerMode_) {
    if (!IsValidUsername(user)) {
      loginError_ = L"用户名需为 3-32 位字母、数字或下划线";
      Invalidate();
      return;
    }
    // 控制面按 UTF-8 字节数校验 6-64，这里用同样的口径，避免多字节密码到服务端才失败。
    const size_t passwordBytes = ToUtf8(password).size();
    if (passwordBytes < 6 || passwordBytes > 64) {
      loginError_ = L"密码长度需在 6-64 之间";
      Invalidate();
      return;
    }
    const std::wstring nickname = TrimW(nickEdit_.text);
    if (!nickname.empty() && RuneCount(nickname) > 32) {
      loginError_ = L"昵称最长 32 个字符";
      Invalidate();
      return;
    }
  } else if (password.empty()) {
    loginError_ = L"请输入密码";
    Invalidate();
    return;
  }
  api_.SetBase(config_.serverUrl);
  api_.SetToken(std::wstring());
  // 重新登录时丢弃上一次持久化的令牌，避免登录失败后磁盘上仍留着已失效的 token。
  if (!config_.token.empty()) {
    config_.token.clear();
    SaveConfig();
  }
  // 开始新一轮认证：丢弃启动时自动登录等旧请求，避免旧 401 把刚登录的会话踢掉。
  NewGeneration();
  api_.ClearHandlers();
  inflightMe_ = false;
  inflightGames_ = false;
  inflightSessions_ = false;
  inflightCreate_ = false;
  inflightStop_ = false;
  booting_ = false;
  loginError_.clear();
  if (registerMode_) {
    std::wstring nickname = TrimW(nickEdit_.text);
    if (nickname.empty()) nickname = user;
    PostRegister(user, password, nickname);
  } else {
    PostLogin(user, password);
  }
}

void App::PostLogin(const std::wstring& user, const std::wstring& password) {
  inflightAuth_ = true;
  loginInfo_ = L"正在登录…";
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  json::Value body = json::Value::MakeObject();
  body.Set("username", json::Value::MakeString(ToUtf8(user)));
  body.Set("password", json::Value::MakeString(ToUtf8(password)));

  api_.Post(L"/api/auth/login", json::Stringify(body),
            [this, gen, user](const HttpResponse& resp) {
              if (gen != generation_) return;
              inflightAuth_ = false;
              const Reply reply = Decode(resp);
              if (!reply.ok) {
                loginError_ = (reply.status == 401) ? L"账号或密码错误（账号被禁用时也会登录失败）"
                                                    : reply.message;
                loginInfo_.clear();
                if (reply.status != 401) ShowToast(reply.message, true);
                UpdateBusy();
                Invalidate();
                return;
              }
              const std::wstring token = ToWide(reply.data.GetString("token"));
              if (token.empty()) {
                loginError_ = L"服务器未返回登录令牌，请联系管理员";
                loginInfo_.clear();
                UpdateBusy();
                Invalidate();
                return;
              }
              config_.token = token;
              config_.lastUsername = user;
              api_.SetToken(token);
              loginError_.clear();
              loginInfo_.clear();

              json::Value fallback = json::Value::MakeObject();
              fallback.Set("username", json::Value::MakeString(ToUtf8(user)));
              const json::Value* userValue = reply.data.Find("user");
              if (!userValue || !userValue->IsObject()) userValue = &fallback;
              EnterLobby(*userValue);
            });
}

void App::PostRegister(const std::wstring& user, const std::wstring& password,
                       const std::wstring& nickname) {
  inflightAuth_ = true;
  loginInfo_ = L"正在注册…";
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  json::Value body = json::Value::MakeObject();
  body.Set("username", json::Value::MakeString(ToUtf8(user)));
  body.Set("password", json::Value::MakeString(ToUtf8(password)));
  body.Set("nickname", json::Value::MakeString(ToUtf8(nickname)));

  api_.Post(L"/api/auth/register", json::Stringify(body),
            [this, gen, user, password](const HttpResponse& resp) {
              if (gen != generation_) return;
              inflightAuth_ = false;
              const Reply reply = Decode(resp);
              if (!reply.ok) {
                loginError_ = reply.message;
                loginInfo_.clear();
                if (reply.status == 0 || reply.message.size() > 36) ShowToast(reply.message, true);
                UpdateBusy();
                Invalidate();
                return;
              }
              // 注册接口不一定返回 token，统一走一次登录。
              loginError_.clear();
              loginInfo_ = L"注册成功，正在登录…";
              PostLogin(user, password);
            });
}

void App::EnterLobby(const json::Value& user) {
  UserInfo info;
  bool parsed = ParseUserValue(user, info);
  if (!parsed) ShowToast(L"登录成功，但用户信息不完整", true);

  username_ = info.username.empty() ? TrimW(userEdit_.text) : info.username;
  nickname_ = info.nickname.empty() ? username_ : info.nickname;
  role_ = info.role;
  balanceKnown_ = info.hasBalance;
  balanceCents_ = info.balanceCents;

  page_ = Page::Lobby;
  tab_ = LobbyTab::Games;
  modal_ = ModalKind::None;
  registerMode_ = false;
  loginError_.clear();
  loginInfo_.clear();
  passEdit_.SetText(std::wstring());
  FocusEdit(std::string());

  config_.token = api_.token();
  config_.lastUsername = username_;
  SaveConfig();

  ui_.ResetScroll();
  UpdateBusy();
  SyncModel();
  Invalidate();

  LoadGames();
  LoadSessions();
  if (!balanceKnown_) LoadMe(false);
  ShowToast(L"欢迎回来，" + nickname_, false);
}

void App::LoadMe(bool boot) {
  if (inflightMe_) return;
  inflightMe_ = true;
  if (boot) booting_ = true;
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  api_.Get(L"/api/me", [this, gen, boot](const HttpResponse& resp) {
    if (gen != generation_) {
      inflightMe_ = false;
      return;
    }
    inflightMe_ = false;
    if (boot) booting_ = false;
    const Reply reply = Decode(resp);
    if (!reply.ok) {
      if (reply.status == 401 || reply.status == 403) {
        DoLogout(L"登录状态已失效，请重新登录", true);
        return;
      }
      if (boot) {
        loginInfo_.clear();
        loginError_ = reply.message;
        if (reply.status == 0 || reply.message.size() > 36) ShowToast(reply.message, true);
      } else {
        ShowToast(L"刷新账户失败：" + reply.message, true);
      }
      UpdateBusy();
      Invalidate();
      return;
    }
    const json::Value* wrapped = reply.data.Find("user");
    const json::Value& user = (wrapped && wrapped->IsObject()) ? *wrapped : reply.data;
    UserInfo info;
    if (ParseUserValue(user, info)) {
      if (!info.username.empty()) username_ = info.username;
      if (!info.nickname.empty()) nickname_ = info.nickname;
      if (!info.role.empty()) role_ = info.role;
      if (info.hasBalance) {
        balanceCents_ = info.balanceCents;
        balanceKnown_ = true;
      }
    }
    if (boot) {
      EnterLobby(user);
      return;
    }
    loginError_.clear();
    UpdateBusy();
    Invalidate();
  });
}

void App::DoLogout(const std::wstring& reason, bool expired) {
  NewGeneration();
  config_.token.clear();
  api_.SetToken(std::wstring());
  SaveConfig();
  api_.ClearHandlers();

  page_ = Page::Login;
  tab_ = LobbyTab::Games;
  modal_ = ModalKind::None;
  registerMode_ = false;
  modalBusy_ = false;
  hoverId_.clear();
  pressedId_.clear();
  focusId_.clear();
  toasts_.clear();
  ui_.SetHover(std::string());
  ui_.SetPressed(std::string());
  username_.clear();
  nickname_.clear();
  role_.clear();
  balanceCents_ = 0;
  balanceKnown_ = false;
  games_.clear();
  categories_.clear();
  sessions_.clear();
  sessionsError_.clear();
  activeCategory_ = L"全部";
  modalGameId_ = 0;
  modalGameName_.clear();
  modalSessionId_ = 0;
  modalSessionLabel_.clear();
  inflightAuth_ = false;
  inflightMe_ = false;
  inflightGames_ = false;
  inflightSessions_ = false;
  inflightCreate_ = false;
  inflightStop_ = false;
  booting_ = false;
  busy_ = false;
  loginError_ = expired ? reason : std::wstring();
  loginInfo_ = expired ? std::wstring() : reason;
  passEdit_.SetText(std::wstring());
  FocusEdit(std::string());
  ui_.ResetScroll();
  UpdateBusy();
  SyncModel();
  Invalidate();
}

void App::LoadGames() {
  if (inflightGames_) return;
  inflightGames_ = true;
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  api_.Get(L"/api/games", [this, gen](const HttpResponse& resp) {
    if (gen != generation_) {
      inflightGames_ = false;
      return;
    }
    inflightGames_ = false;
    const Reply reply = Decode(resp);
    if (!reply.ok) {
      if (reply.status == 401) {
        DoLogout(L"登录已过期，请重新登录", true);
        return;
      }
      ShowToast(L"加载游戏库失败：" + reply.message, true);
      UpdateBusy();
      Invalidate();
      return;
    }
    ParseGames(reply.data);
    UpdateBusy();
    Invalidate();
  });
}

void App::LoadSessions() {
  if (inflightSessions_) return;
  inflightSessions_ = true;
  nextSessionsPoll_ = GetTickCount64() + 5000;
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  api_.Get(L"/api/sessions?limit=50", [this, gen](const HttpResponse& resp) {
    if (gen != generation_) {
      inflightSessions_ = false;
      return;
    }
    inflightSessions_ = false;
    nextSessionsPoll_ = GetTickCount64() + 5000;
    const Reply reply = Decode(resp);
    if (!reply.ok) {
      if (reply.status == 401) {
        DoLogout(L"登录已过期，请重新登录", true);
        return;
      }
      sessionsError_ = reply.message;
      if (!sessions_.empty()) ShowToast(L"刷新会话失败：" + reply.message, true);
      UpdateBusy();
      Invalidate();
      return;
    }
    sessionsError_.clear();
    ParseSessions(reply.data);
    UpdateBusy();
    Invalidate();
  });
}

void App::RefreshAll() {
  if (page_ != Page::Lobby) return;
  LoadMe(false);
  LoadGames();
  LoadSessions();
}

// ---------------- 数据解析 ----------------

void App::ParseGames(const json::Value& data) {
  const std::vector<const json::Value*> list =
      ExtractList(data, {"items", "list", "games", "data", "rows"});
  games_.clear();
  categories_.clear();
  categories_.push_back(L"全部");

  for (const json::Value* item : list) {
    if (!item || !item->IsObject()) continue;
    const long long id = item->GetInt64("id", 0);
    if (id <= 0) continue;
    GameCard card;
    card.id = id;
    card.name = ToWide(item->GetString("name"));
    if (card.name.empty()) card.name = L"未命名游戏";
    card.category = ToWide(item->GetString("category"));
    card.publisher = ToWide(item->GetString("publisher"));
    card.cover = ToWide(item->GetString("cover"));
    card.pricePerMinuteCents = item->GetInt64("pricePerMinuteCents", 0);
    games_.push_back(card);
    if (!card.category.empty() &&
        std::find(categories_.begin() + 1, categories_.end(), card.category) ==
            categories_.end()) {
      categories_.push_back(card.category);
    }
  }
  if (std::find(categories_.begin(), categories_.end(), activeCategory_) == categories_.end()) {
    activeCategory_ = L"全部";
  }
}

void App::ParseSessions(const json::Value& data) {
  const std::vector<const json::Value*> list =
      ExtractList(data, {"items", "list", "sessions", "data", "rows"});
  sessions_.clear();
  for (const json::Value* item : list) {
    if (!item || !item->IsObject()) continue;
    const long long id = item->GetInt64("id", 0);
    if (id <= 0) continue;
    SessionRow row;
    row.id = id;
    row.sessionNo = ToWide(item->GetString("sessionNo"));
    if (row.sessionNo.empty()) row.sessionNo = L"CG" + std::to_wstring(id);
    row.gameName = ToWide(item->GetString("gameName"));
    if (row.gameName.empty()) row.gameName = L"游戏 #" + std::to_wstring(item->GetInt64("gameId", 0));
    row.status = ToWide(item->GetString("status"));
    row.quality = ToWide(item->GetString("quality"));
    row.lastError = ToWide(item->GetString("lastError"));
    row.usedSeconds = item->GetInt64("usedSeconds", 0);
    row.billedCents = item->GetInt64("billedCents", 0);
    row.pricePerMinuteCents = item->GetInt64("pricePerMinuteCents", 0);
    row.lastHeartbeatEpoch = ParseIso8601Utc(ToWide(item->GetString("lastHeartbeatAt")));
    sessions_.push_back(row);
  }
}

// ---------------- 会话与播放器 ----------------

void App::OpenQualityModal(const GameCard& game) {
  modal_ = ModalKind::Quality;
  modalGameId_ = game.id;
  modalGameName_ = game.name;
  modalBusy_ = false;
  if (IsAllowedQuality(config_.quality)) quality_ = config_.quality;
  Invalidate();
}

void App::CloseModal() {
  modal_ = ModalKind::None;
  modalBusy_ = false;
  modalGameId_ = 0;
  modalGameName_.clear();
  modalSessionId_ = 0;
  modalSessionLabel_.clear();
  Invalidate();
}

void App::StartSession(long long gameId, const std::wstring& quality) {
  if (inflightCreate_ || gameId <= 0) return;
  const std::wstring q = IsAllowedQuality(quality) ? quality : kDefaultQuality;
  inflightCreate_ = true;
  modalBusy_ = true;
  config_.quality = q;
  SaveConfig();
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  json::Value body = json::Value::MakeObject();
  body.Set("gameId", json::Value::MakeNumber(static_cast<double>(gameId)));
  body.Set("quality", json::Value::MakeString(ToUtf8(q)));

  api_.Post(L"/api/sessions", json::Stringify(body),
            [this, gen](const HttpResponse& resp) {
    if (gen != generation_) {
      inflightCreate_ = false;
      modalBusy_ = false;
      return;
    }
    inflightCreate_ = false;
    modalBusy_ = false;
    const Reply reply = Decode(resp);
    if (!reply.ok) {
      if (reply.status == 401) {
        DoLogout(L"登录已过期，请重新登录", true);
        return;
      }
      ShowToast(L"启动会话失败：" + reply.message, true);
      UpdateBusy();
      Invalidate();
      return;
    }
    const json::Value* session = reply.data.Find("session");
    const json::Value* stream = reply.data.Find("stream");
    if (!session || !session->IsObject() || !stream || !stream->IsObject()) {
      ShowToast(L"服务器返回的会话数据不完整", true);
      UpdateBusy();
      Invalidate();
      return;
    }
    const std::wstring sessionNo = ToWide(session->GetString("sessionNo"));
    const long long sessionId = session->GetInt64("id", 0);
    const std::wstring wsUrl = ToWide(stream->GetString("wsUrl"));
    const std::wstring token = ToWide(stream->GetString("token"));
    const long long remaining = reply.data.GetInt64("remainingSeconds", 0);

    CloseModal();
    tab_ = LobbyTab::Sessions;
    ui_.ResetScroll();
    LoadSessions();
    LoadMe(false);
    UpdateBusy();
    Invalidate();

    if (sessionNo.empty() || wsUrl.empty() || token.empty()) {
      ShowToast(L"会话已创建，但播放参数缺失（wsUrl/token），无法启动播放器", true);
      return;
    }
    std::wstring command;
    if (LaunchPlayer(wsUrl, sessionNo, token, sessionId, command)) {
      std::wstring text = L"会话 " + sessionNo + L" 已创建，播放器已启动";
      if (remaining > 0) text += L"（剩余可用 " + FormatDurationW(remaining) + L"）";
      ShowToast(text, false);
    } else {
      ShowToast(L"会话 " + sessionNo + L" 已创建，请手动启动播放器", true);
    }
  }, kCreateSessionTimeoutMs);
}

void App::StopSession(long long sessionId) {
  if (inflightStop_ || sessionId <= 0) return;
  inflightStop_ = true;
  modalBusy_ = true;
  UpdateBusy();
  Invalidate();

  const unsigned long long gen = generation_;
  api_.Post(L"/api/sessions/" + std::to_wstring(sessionId) + L"/stop", "{}",
            [this, gen](const HttpResponse& resp) {
              if (gen != generation_) {
                inflightStop_ = false;
                modalBusy_ = false;
                return;
              }
              inflightStop_ = false;
              modalBusy_ = false;
              const Reply reply = Decode(resp);
              if (!reply.ok) {
                if (reply.status == 401) {
                  DoLogout(L"登录已过期，请重新登录", true);
                  return;
                }
                ShowToast(L"结束会话失败：" + reply.message, true);
              } else {
                ShowToast(L"会话已结束，费用已结算", false);
              }
              CloseModal();
              LoadSessions();
              LoadMe(false);
              UpdateBusy();
              Invalidate();
            });
}

bool App::LaunchPlayer(const std::wstring& wsUrl, const std::wstring& sessionNo,
                       const std::wstring& token, long long sessionId,
                       std::wstring& fullCommand) {
  const std::wstring configured = TrimW(config_.playerPath);
  std::wstring exePath = configured;
  if (exePath.empty()) exePath = JoinPath(GetExeDir(), L"cg-player.exe");
  // 配置了 playerPath 但文件已被移走时回退到程序同目录，符合“先配置、再同目录”的查找顺序。
  bool fellBack = false;
  if (!configured.empty() && !FileExistsW(exePath)) {
    const std::wstring fallback = JoinPath(GetExeDir(), L"cg-player.exe");
    if (FileExistsW(fallback)) {
      exePath = fallback;
      fellBack = true;
    }
  }

  std::wstring args = L"--signaling " + QuoteArg(wsUrl) + L" --session " +
                      QuoteArg(sessionNo) + L" --token " + QuoteArg(token);
  // 控制面按心跳计费，超过 90 秒无心跳会自动结算关闭会话；播放器要三个参数同时提供才启用心跳。
  // 缺任意一项时整体不追加，让播放器按“未启用心跳”运行（日志会提示），避免半套参数直接启动失败。
  const std::wstring controlBase = TrimW(config_.serverUrl);
  const std::wstring userToken = api_.token();
  if (sessionId > 0 && !controlBase.empty() && !userToken.empty() &&
      (HasPrefixIW(controlBase, L"http://") || HasPrefixIW(controlBase, L"https://"))) {
    args += L" --control " + QuoteArg(controlBase) + L" --control-token " + QuoteArg(userToken) +
            L" --session-id " + std::to_wstring(sessionId);
  }
  fullCommand = QuoteArg(exePath) + L" " + args;

  if (!FileExistsW(exePath)) {
    std::wstring message = L"未找到播放器程序：\n" + exePath;
    if (!configured.empty()) {
      message += L"\n\n配置的 playerPath：" + configured + L"（文件不存在，已尝试回退到程序同目录）";
    }
    message += L"\n\n请把 cg-player.exe 放到本程序同目录（或在配置文件中设置 playerPath）：\n" +
               config_.Path() + L"\n\n会话已创建，也可复制下面的命令行手动启动：\n\n" + fullCommand +
               L"\n\n注意：命令行含登录令牌与串流令牌，请勿截图或分享。";
    MessageBoxW(hwnd_, message.c_str(), L"未找到播放器", MB_OK | MB_ICONWARNING);
    return false;
  }
  if (fellBack) ShowToast(L"配置的播放器路径不存在，已改用程序同目录的 cg-player.exe", true);

  std::vector<wchar_t> buffer(fullCommand.begin(), fullCommand.end());
  buffer.push_back(L'\0');

  std::wstring workDir = GetExeDir();
  const size_t slash = exePath.find_last_of(L"\\/");
  if (slash != std::wstring::npos) workDir = exePath.substr(0, slash);

  STARTUPINFOW startup{};
  startup.cb = sizeof(startup);
  PROCESS_INFORMATION process{};
  const BOOL started =
      CreateProcessW(exePath.c_str(), buffer.data(), nullptr, nullptr, FALSE, 0, nullptr,
                     workDir.c_str(), &startup, &process);
  if (!started) {
    const std::wstring message = L"启动播放器失败：" + FormatWin32Error(GetLastError()) +
                                 L"\n\n完整命令行：\n\n" + fullCommand +
                                 L"\n\n注意：命令行含登录令牌与串流令牌，请勿截图或分享。";
    MessageBoxW(hwnd_, message.c_str(), L"启动播放器失败", MB_OK | MB_ICONERROR);
    return false;
  }
  CloseHandle(process.hThread);
  CloseHandle(process.hProcess);
  return true;
}

// ---------------- 通用辅助 ----------------

App::Reply App::Decode(const HttpResponse& response) const {
  Reply reply;
  reply.status = response.status;
  if (!response.networkOk) {
    reply.ok = false;
    reply.message = L"网络错误：" + ToWide(response.error);
    return reply;
  }
  const bool httpOk = response.status >= 200 && response.status < 300;
  if (response.body.empty()) {
    reply.ok = httpOk;
    if (!httpOk) reply.message = StatusMessage(response.status);
    return reply;
  }
  json::Value root;
  std::string error;
  if (!json::Parse(response.body, root, error)) {
    reply.ok = false;
    reply.message = httpOk ? (L"服务器返回了无法解析的数据：" + ToWide(error))
                           : StatusMessage(response.status);
    return reply;
  }
  if (!root.IsObject()) {
    // 部分接口可能直接返回数组，按 data 处理。
    reply.ok = httpOk;
    if (httpOk) {
      reply.data = root;
    } else {
      reply.message = StatusMessage(response.status);
    }
    return reply;
  }

  const long long code = root.GetInt64("code", 0);
  const std::wstring msg = ToWide(root.GetString("msg"));
  const json::Value* data = root.Find("data");
  if (httpOk && code == 0) {
    reply.ok = true;
    if (data) reply.data = *data;
    return reply;
  }
  reply.ok = false;
  reply.message = msg.empty() ? StatusMessage(response.status) : msg;
  return reply;
}

std::vector<const json::Value*> App::ExtractList(const json::Value& data,
                                                 std::initializer_list<const char*> keys) {
  std::vector<const json::Value*> out;
  if (data.IsArray()) {
    out.reserve(data.items().size());
    for (const auto& item : data.items()) out.push_back(&item);
    return out;
  }
  if (!data.IsObject()) return out;
  for (const char* key : keys) {
    const json::Value* value = data.Find(key);
    if (value && value->IsArray()) {
      out.reserve(value->items().size());
      for (const auto& item : value->items()) out.push_back(&item);
      return out;
    }
  }
  return out;
}

std::wstring App::StatusMessage(int status) {
  std::wstring text;
  switch (status) {
    case 400:
      text = L"请求参数有误，请检查输入";
      break;
    case 401:
      text = L"未登录或登录已过期，请重新登录";
      break;
    case 403:
      text = L"没有权限执行该操作";
      break;
    case 404:
      text = L"请求的资源不存在";
      break;
    case 405:
      text = L"服务器不支持该请求方法";
      break;
    case 409:
      text = L"操作冲突（余额不足或会话状态不允许）";
      break;
    case 422:
      text = L"提交的数据不符合要求";
      break;
    case 429:
      text = L"请求过于频繁，请稍后再试";
      break;
    case 500:
      text = L"服务器内部错误";
      break;
    case 502:
      text = L"服务暂时不可用（可能没有可用节点）";
      break;
    case 503:
      text = L"服务暂时不可用，请稍后重试";
      break;
    case 504:
      text = L"网关超时，请稍后重试";
      break;
    default:
      text = L"请求失败";
      break;
  }
  return L"请求失败（HTTP " + std::to_wstring(status) + L"）：" + text;
}

void App::SyncModel() {
  model_.page = page_;
  model_.tab = tab_;
  model_.modal = modal_;
  model_.busy = busy_;
  model_.busyText = busyText_;

  model_.serverEdit = &serverEdit_;
  model_.userEdit = &userEdit_;
  model_.passEdit = &passEdit_;
  model_.nickEdit = &nickEdit_;
  model_.registerMode = registerMode_;
  model_.loginError = loginError_;
  model_.loginInfo = loginInfo_;

  model_.nickname = nickname_;
  model_.username = username_;
  model_.role = role_;
  model_.balanceCents = balanceCents_;
  model_.balanceKnown = balanceKnown_;
  model_.games = games_;
  model_.categories = categories_;
  model_.activeCategory = activeCategory_;
  model_.sessions = sessions_;
  const int64_t now = NowUnix();
  for (auto& row : model_.sessions) {
    if (row.status == L"running" && row.lastHeartbeatEpoch > 0) {
      const int64_t extra = now - row.lastHeartbeatEpoch;
      row.liveExtraSeconds = extra > 0 ? extra : 0;
    } else {
      row.liveExtraSeconds = 0;
    }
  }
  model_.sessionsError = sessionsError_;

  model_.modalGameId = modalGameId_;
  model_.modalGameName = modalGameName_;
  model_.quality = quality_;
  model_.modalBusy = modalBusy_;
  model_.modalSessionId = modalSessionId_;
  model_.modalSessionLabel = modalSessionLabel_;

  model_.caretVisible = caretVisible_;
  model_.toasts = toasts_;
  model_.version = version_;
}

void App::UpdateBusy() {
  busy_ = inflightAuth_ || inflightMe_ || inflightGames_ || inflightSessions_ ||
          inflightCreate_ || inflightStop_ || booting_;
  if (inflightCreate_) {
    busyText_ = L"创建会话…";
  } else if (inflightStop_) {
    busyText_ = L"结束会话…";
  } else if (inflightAuth_) {
    busyText_ = registerMode_ ? L"注册中…" : L"登录中…";
  } else if (inflightGames_) {
    busyText_ = L"加载游戏库…";
  } else if (inflightSessions_) {
    busyText_ = L"加载会话…";
  } else if (inflightMe_) {
    busyText_ = booting_ ? L"验证登录状态…" : L"同步账户…";
  } else {
    busyText_.clear();
  }
}

void App::ShowToast(const std::wstring& text, bool error) {
  if (text.empty()) return;
  Toast toast;
  toast.text = text;
  toast.error = error;
  toast.expireAt = GetTickCount64() + (error ? 8000ULL : 5000ULL);
  toasts_.push_back(toast);
  while (toasts_.size() > kMaxToasts) toasts_.erase(toasts_.begin());
  Invalidate();
}

void App::TickToasts() {
  if (toasts_.empty()) return;
  const unsigned long long now = GetTickCount64();
  const size_t before = toasts_.size();
  toasts_.erase(std::remove_if(toasts_.begin(), toasts_.end(),
                               [now](const Toast& toast) { return toast.expireAt <= now; }),
                toasts_.end());
  if (toasts_.size() != before) Invalidate();
}

void App::Invalidate() {
  if (hwnd_) InvalidateRect(hwnd_, nullptr, FALSE);
}

void App::SaveConfig() {
  config_.Save();
}

void App::NewGeneration() {
  ++generation_;
  nextSessionsPoll_ = 0;
}

}  // namespace cg
