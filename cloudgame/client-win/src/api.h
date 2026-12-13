// 基于 WinHTTP 的异步 HTTP 客户端：工作线程发请求，结果以 Windows 消息回到 UI 线程。
#pragma once

#include <windows.h>
#include <winhttp.h>

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <functional>
#include <map>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

namespace cg {

// 一次 HTTP 调用的结果。networkOk=false 表示根本没拿到 HTTP 响应（连接失败/超时/地址非法）。
struct HttpResponse {
  bool networkOk = false;
  int status = 0;
  std::string body;   // UTF-8
  std::string error;  // 中文错误描述，仅 networkOk=false 时使用
};

class ApiClient {
 public:
  using Handler = std::function<void(const HttpResponse&)>;

  static constexpr UINT kResultMessage = WM_APP + 0x21;

  ApiClient();
  ~ApiClient();

  // 结果消息发往的窗口；必须在创建窗口后设置。
  void SetWindow(HWND hwnd);

  // 线程安全：可在请求进行中修改，只影响后续请求。
  void SetBase(std::wstring baseUrl);
  void SetToken(std::wstring token);
  std::wstring base() const;
  std::wstring token() const;

  void Get(const std::wstring& path, Handler handler);
  // receiveTimeoutMs 为 0 时使用默认接收超时；创建会话等可能耗时较长的请求可单独放宽。
  void Post(const std::wstring& path, const std::string& jsonBody, Handler handler,
            int receiveTimeoutMs = 0);

  // 停止工作线程（阻塞直到线程退出），应在窗口销毁后调用。
  void Shutdown();

  // 主线程：丢弃尚未派发的回调（窗口销毁/退出登录时清理）。
  void ClearHandlers();

  // 主线程：处理 kResultMessage 消息携带的请求 id。
  void HandleResult(WPARAM id);

 private:
  struct Job {
    std::wstring method;
    std::wstring path;
    std::wstring baseUrl;
    std::wstring token;
    std::string body;
    // 单请求接收超时（毫秒）；0 表示沿用会话默认值。
    int receiveTimeoutMs = 0;
    uint64_t id = 0;
  };

  void Submit(Job job, Handler handler);
  void WorkerLoop();
  static HttpResponse DoRequest(HINTERNET session, const Job& job);

  std::vector<std::thread> workers_;
  std::mutex queueMutex_;
  std::condition_variable queueCv_;
  std::deque<Job> queue_;
  bool stopping_ = false;

  std::atomic<HWND> hwnd_{nullptr};
  std::atomic<uint64_t> nextId_{1};

  mutable std::mutex metaMutex_;
  std::wstring base_ = L"http://127.0.0.1:8090";
  std::wstring token_;

  std::mutex resultMutex_;  // 保护 handlers_ / results_
  std::map<uint64_t, Handler> handlers_;
  std::map<uint64_t, HttpResponse> results_;
};

// 由接口返回体判断是否为“令牌失效”，供 UI 层统一处理登录过期。
bool IsUnauthorized(const HttpResponse& resp);

}  // namespace cg
