#include "api.h"

#include <winhttp.h>

#include <algorithm>
#include <cstdio>
#include <cstring>

#include "util.h"

namespace cg {
namespace {

constexpr size_t kMaxBody = 8u * 1024u * 1024u;  // 8MB，防御异常响应
constexpr DWORD kResolveTimeoutMs = 4000;
constexpr DWORD kConnectTimeoutMs = 3000;
constexpr DWORD kSendTimeoutMs = 5000;
constexpr DWORD kReceiveTimeoutMs = 10000;

struct ParsedBase {
  bool https = false;
  std::wstring host;
  INTERNET_PORT port = 80;
  std::wstring prefix;  // 以 '/' 开头，可能为空
};

std::wstring ToLowerAscii(const std::wstring& s) {
  std::wstring out = s;
  std::transform(out.begin(), out.end(), out.begin(), [](wchar_t c) {
    if (c >= L'A' && c <= L'Z') return static_cast<wchar_t>(c - L'A' + L'a');
    return c;
  });
  return out;
}

bool ParsePort(const std::wstring& text, INTERNET_PORT& out) {
  if (text.empty() || text.size() > 5) return false;
  unsigned long value = 0;
  for (wchar_t c : text) {
    if (c < L'0' || c > L'9') return false;
    value = value * 10 + static_cast<unsigned long>(c - L'0');
  }
  if (value == 0 || value > 65535) return false;
  out = static_cast<INTERNET_PORT>(value);
  return true;
}

// 支持 http(s)://host[:port][/prefix]，host 可为 IPv4/域名/[IPv6]。
bool ParseBaseUrl(const std::wstring& url, ParsedBase& out) {
  std::wstring input = TrimW(url);
  if (input.empty()) return false;
  std::wstring lower = ToLowerAscii(input);
  size_t schemeEnd = lower.find(L"://");
  if (schemeEnd == std::wstring::npos) return false;
  std::wstring scheme = lower.substr(0, schemeEnd);
  if (scheme != L"http" && scheme != L"https") return false;
  out.https = (scheme == L"https");
  out.port = out.https ? 443 : 80;

  size_t hostStart = schemeEnd + 3;
  size_t pathStart = input.find_first_of(L"/?#", hostStart);
  std::wstring authority =
      input.substr(hostStart, pathStart == std::wstring::npos ? std::wstring::npos
                                                              : pathStart - hostStart);
  if (authority.empty()) return false;

  std::wstring hostPart = authority;
  std::wstring portPart;
  if (authority[0] == L'[') {
    size_t close = authority.find(L']');
    if (close == std::wstring::npos) return false;
    hostPart = authority.substr(1, close - 1);
    if (close + 1 < authority.size()) {
      if (authority[close + 1] != L':') return false;
      portPart = authority.substr(close + 2);
    }
  } else {
    size_t colon = authority.rfind(L':');
    if (colon != std::wstring::npos) {
      hostPart = authority.substr(0, colon);
      portPart = authority.substr(colon + 1);
    }
  }
  if (hostPart.empty()) return false;
  if (!portPart.empty() && !ParsePort(portPart, out.port)) return false;
  out.host = hostPart;

  if (pathStart != std::wstring::npos && input[pathStart] == L'/') {
    std::wstring prefix = input.substr(pathStart);
    size_t cut = prefix.find_first_of(L"?#");
    if (cut != std::wstring::npos) prefix = prefix.substr(0, cut);
    while (!prefix.empty() && prefix.back() == L'/') prefix.pop_back();
    out.prefix = prefix;
  }
  return true;
}

std::wstring JoinUrlPath(const std::wstring& prefix, const std::wstring& path) {
  std::wstring full = prefix.empty() ? L"/" : prefix;
  if (path.empty()) return full;
  if (full.back() != L'/') full.push_back(L'/');
  if (path.front() == L'/') {
    full.append(path.begin() + 1, path.end());
  } else {
    full += path;
  }
  return full;
}

std::string ErrorText(const std::wstring& text) {
  return ToUtf8(text);
}

// 把 WinHTTP 错误码翻译成可操作的中文提示。
std::string DescribeWinHttpError(DWORD code) {
  std::wstring hint;
  switch (code) {
    case ERROR_WINHTTP_CANNOT_CONNECT:
      hint = L"无法连接服务器（请确认服务已启动，地址与端口正确）";
      break;
    case ERROR_WINHTTP_NAME_NOT_RESOLVED:
      hint = L"无法解析服务器域名（请检查地址拼写或网络）";
      break;
    case ERROR_WINHTTP_TIMEOUT:
      hint = L"连接服务器超时（请检查网络或服务器负载）";
      break;
    case ERROR_WINHTTP_CONNECTION_ERROR:
      hint = L"与服务器的连接被中断";
      break;
    case ERROR_WINHTTP_SECURE_FAILURE:
    case ERROR_WINHTTP_SECURE_CERT_CN_INVALID:
    case ERROR_WINHTTP_SECURE_CERT_DATE_INVALID:
    case ERROR_WINHTTP_SECURE_INVALID_CA:
      hint = L"HTTPS 证书校验失败（自签名证书请改用 http 或安装证书）";
      break;
    case ERROR_WINHTTP_CLIENT_AUTH_CERT_NEEDED:
      hint = L"服务器要求客户端证书，当前客户端未配置";
      break;
    case ERROR_WINHTTP_INVALID_SERVER_RESPONSE:
      hint = L"服务器返回了无法识别的响应（请确认地址指向控制面而不是其他服务）";
      break;
    case ERROR_WINHTTP_REDIRECT_FAILED:
      hint = L"服务器重定向失败（请直接填写最终地址）";
      break;
    case ERROR_WINHTTP_RESEND_REQUEST:
      hint = L"请求被服务器要求重发，已超过重试次数";
      break;
    case ERROR_WINHTTP_HEADER_NOT_FOUND:
      hint = L"响应缺少必要的 HTTP 头";
      break;
    case ERROR_WINHTTP_AUTO_PROXY_SERVICE_ERROR:
      hint = L"读取系统代理设置失败（可在系统设置中关闭代理后重试）";
      break;
    case ERROR_WINHTTP_OPERATION_CANCELLED:
      hint = L"请求已被取消";
      break;
    case ERROR_WINHTTP_INVALID_URL:
    case ERROR_WINHTTP_UNRECOGNIZED_SCHEME:
      hint = L"服务器地址格式不正确（应形如 http://127.0.0.1:8090）";
      break;
    case ERROR_NOT_ENOUGH_MEMORY:
      hint = L"内存不足，请求未发出";
      break;
    default:
      hint = L"网络请求失败";
      break;
  }
  return ErrorText(hint + L"：" + FormatWin32Error(code));
}

std::string ReadBody(HINTERNET request) {
  std::string body;
  for (;;) {
    DWORD available = 0;
    if (!WinHttpQueryDataAvailable(request, &available)) break;
    if (available == 0) break;
    if (body.size() + available > kMaxBody) break;
    std::string chunk(static_cast<size_t>(available), '\0');
    DWORD read = 0;
    if (!WinHttpReadData(request, &chunk[0], available, &read)) break;
    if (read == 0) break;
    chunk.resize(static_cast<size_t>(read));
    body += chunk;
  }
  return body;
}

}  // namespace

ApiClient::ApiClient() {
  // 两个工作线程：刷新大厅时“用户信息 + 游戏库 + 会话”可并行，避免串行等待。
  for (int i = 0; i < 2; ++i) {
    workers_.emplace_back([this]() { WorkerLoop(); });
  }
}

ApiClient::~ApiClient() {
  Shutdown();
  ClearHandlers();
}

void ApiClient::SetWindow(HWND hwnd) {
  hwnd_.store(hwnd);
}

void ApiClient::SetBase(std::wstring baseUrl) {
  std::lock_guard<std::mutex> lock(metaMutex_);
  base_ = std::move(baseUrl);
}

std::wstring ApiClient::base() const {
  std::lock_guard<std::mutex> lock(metaMutex_);
  return base_;
}

void ApiClient::SetToken(std::wstring token) {
  std::lock_guard<std::mutex> lock(metaMutex_);
  token_ = std::move(token);
}

std::wstring ApiClient::token() const {
  std::lock_guard<std::mutex> lock(metaMutex_);
  return token_;
}

void ApiClient::Get(const std::wstring& path, Handler handler) {
  Job job;
  job.method = L"GET";
  job.path = path;
  {
    std::lock_guard<std::mutex> lock(metaMutex_);
    job.baseUrl = base_;
    job.token = token_;
  }
  Submit(std::move(job), std::move(handler));
}

void ApiClient::Post(const std::wstring& path, const std::string& jsonBody, Handler handler,
                     int receiveTimeoutMs) {
  Job job;
  job.method = L"POST";
  job.path = path;
  job.body = jsonBody;
  job.receiveTimeoutMs = receiveTimeoutMs;
  {
    std::lock_guard<std::mutex> lock(metaMutex_);
    job.baseUrl = base_;
    job.token = token_;
  }
  Submit(std::move(job), std::move(handler));
}

void ApiClient::Submit(Job job, Handler handler) {
  const uint64_t id = nextId_.fetch_add(1);
  job.id = id;
  {
    std::lock_guard<std::mutex> lock(resultMutex_);
    handlers_[id] = std::move(handler);
  }
  {
    std::lock_guard<std::mutex> lock(queueMutex_);
    queue_.push_back(std::move(job));
  }
  queueCv_.notify_one();
}

void ApiClient::WorkerLoop() {
  HINTERNET session = WinHttpOpen(L"cg-client/1.0 (Windows)",
                                  WINHTTP_ACCESS_TYPE_DEFAULT_PROXY, WINHTTP_NO_PROXY_NAME,
                                  WINHTTP_NO_PROXY_BYPASS, 0);
  if (session) {
    WinHttpSetTimeouts(session, kResolveTimeoutMs, kConnectTimeoutMs, kSendTimeoutMs,
                       kReceiveTimeoutMs);
  }

  for (;;) {
    Job job;
    {
      std::unique_lock<std::mutex> lock(queueMutex_);
      queueCv_.wait(lock, [this]() { return stopping_ || !queue_.empty(); });
      if (queue_.empty()) break;  // stopping_ 且队列已空
      job = std::move(queue_.front());
      queue_.pop_front();
    }

    HttpResponse response;
    if (!session) {
      response.networkOk = false;
      response.error = ErrorText(L"无法初始化网络组件（WinHTTP 不可用）");
    } else {
      response = DoRequest(session, job);
    }
    if (!response.networkOk) response.status = 0;

    HWND target = hwnd_.load();
    bool delivered = false;
    {
      std::lock_guard<std::mutex> lock(resultMutex_);
      auto it = handlers_.find(job.id);
      if (it != handlers_.end() && target) {
        results_[job.id] = std::move(response);
      } else {
        handlers_.erase(job.id);  // 窗口已销毁或已清理，直接丢弃
      }
    }
    if (target) {
      delivered = PostMessageW(target, kResultMessage, static_cast<WPARAM>(job.id), 0) != FALSE;
    }
    if (!delivered) {
      std::lock_guard<std::mutex> lock(resultMutex_);
      results_.erase(job.id);
      handlers_.erase(job.id);
    }
  }

  if (session) WinHttpCloseHandle(session);
}

void ApiClient::Shutdown() {
  {
    std::lock_guard<std::mutex> lock(queueMutex_);
    if (stopping_) return;
    stopping_ = true;
  }
  queueCv_.notify_all();
  for (auto& worker : workers_) {
    if (worker.joinable()) worker.join();
  }
  workers_.clear();
}

void ApiClient::ClearHandlers() {
  std::lock_guard<std::mutex> lock(resultMutex_);
  handlers_.clear();
  results_.clear();
}

void ApiClient::HandleResult(WPARAM id) {
  Handler handler;
  HttpResponse response;
  {
    std::lock_guard<std::mutex> lock(resultMutex_);
    auto hit = results_.find(static_cast<uint64_t>(id));
    if (hit != results_.end()) {
      response = std::move(hit->second);
      results_.erase(hit);
    }
    auto handlerIt = handlers_.find(static_cast<uint64_t>(id));
    if (handlerIt != handlers_.end()) {
      handler = std::move(handlerIt->second);
      handlers_.erase(handlerIt);
    }
  }
  if (handler) handler(response);
}

HttpResponse ApiClient::DoRequest(HINTERNET session, const Job& job) {
  HttpResponse result;

  ParsedBase base;
  if (!ParseBaseUrl(job.baseUrl, base)) {
    result.error = ErrorText(L"服务器地址无效（应形如 http://127.0.0.1:8090）");
    return result;
  }

  // 部分接口（如创建会话要等节点分配/拉起 agent）可能超过默认 10 秒接收超时，
  // 按请求放宽；会话由单个工作线程独占，但同一线程的后续请求必须复位为默认值，
  // 否则一次 35 秒的创建请求会让后续列表请求也等 35 秒。
  WinHttpSetTimeouts(session, kResolveTimeoutMs, kConnectTimeoutMs, kSendTimeoutMs,
                     job.receiveTimeoutMs > 0 ? static_cast<int>(job.receiveTimeoutMs)
                                              : static_cast<int>(kReceiveTimeoutMs));

  HINTERNET connection = WinHttpConnect(session, base.host.c_str(), base.port, 0);
  if (!connection) {
    result.error = DescribeWinHttpError(GetLastError());
    return result;
  }

  const std::wstring fullPath = JoinUrlPath(base.prefix, job.path);
  HINTERNET request =
      WinHttpOpenRequest(connection, job.method.c_str(), fullPath.c_str(), nullptr,
                         WINHTTP_NO_REFERER, WINHTTP_DEFAULT_ACCEPT_TYPES,
                         base.https ? WINHTTP_FLAG_SECURE : 0);
  if (!request) {
    DWORD code = GetLastError();
    WinHttpCloseHandle(connection);
    result.error = DescribeWinHttpError(code);
    return result;
  }

  std::wstring headers = L"Accept: application/json\r\n"
                         L"Accept-Encoding: identity\r\n"
                         L"User-Agent: cg-client/1.0\r\n";
  if (!job.token.empty()) {
    headers += L"Authorization: Bearer " + job.token + L"\r\n";
  }
  if (!job.body.empty()) {
    headers += L"Content-Type: application/json; charset=utf-8\r\n";
  }

  LPVOID bodyPtr = job.body.empty() ? nullptr : const_cast<char*>(job.body.data());
  DWORD bodyLen = static_cast<DWORD>(job.body.size());
  BOOL sent = WinHttpSendRequest(request, headers.c_str(), static_cast<DWORD>(-1), bodyPtr, bodyLen,
                                 bodyLen, 0);
  if (!sent) {
    DWORD code = GetLastError();
    WinHttpCloseHandle(request);
    WinHttpCloseHandle(connection);
    result.error = DescribeWinHttpError(code);
    return result;
  }

  if (!WinHttpReceiveResponse(request, nullptr)) {
    DWORD code = GetLastError();
    WinHttpCloseHandle(request);
    WinHttpCloseHandle(connection);
    result.error = DescribeWinHttpError(code);
    return result;
  }

  DWORD status = 0;
  DWORD statusSize = sizeof(status);
  if (!WinHttpQueryHeaders(request, WINHTTP_QUERY_STATUS_CODE | WINHTTP_QUERY_FLAG_NUMBER,
                           WINHTTP_HEADER_NAME_BY_INDEX, &status, &statusSize,
                           WINHTTP_NO_HEADER_INDEX)) {
    DWORD code = GetLastError();
    WinHttpCloseHandle(request);
    WinHttpCloseHandle(connection);
    result.error = ErrorText(L"读取 HTTP 状态码失败：" + FormatWin32Error(code));
    return result;
  }

  result.networkOk = true;
  result.status = static_cast<int>(status);
  result.body = ReadBody(request);

  WinHttpCloseHandle(request);
  WinHttpCloseHandle(connection);
  return result;
}

bool IsUnauthorized(const HttpResponse& resp) {
  return resp.networkOk && resp.status == 401;
}

}  // namespace cg
