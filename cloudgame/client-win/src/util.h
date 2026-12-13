// 通用工具：UTF-8/UTF-16 转换、路径、时间、金额/时长格式化、Win32 错误文本。
#pragma once

#include <windows.h>

#include <cstdint>
#include <string>
#include <vector>

namespace cg {

// ---- COM 智能指针（不依赖 ATL/WRL，MinGW 下也可用） ----
template <typename T>
class Com {
 public:
  Com() = default;
  ~Com() { Reset(); }
  Com(const Com&) = delete;
  Com& operator=(const Com&) = delete;
  Com(Com&& other) noexcept : ptr_(other.ptr_) { other.ptr_ = nullptr; }
  Com& operator=(Com&& other) noexcept {
    if (this != &other) {
      Reset();
      ptr_ = other.ptr_;
      other.ptr_ = nullptr;
    }
    return *this;
  }

  T* Get() const { return ptr_; }
  T* operator->() const { return ptr_; }
  // 允许把 Com 直接传给接收裸指针的 API（不转移所有权）。
  operator T*() const { return ptr_; }

  // 用于 CreateXxx(&ptr)：先释放旧对象。
  T** GetAddressOf() {
    Reset();
    return &ptr_;
  }

  void Reset() {
    if (ptr_) {
      ptr_->Release();
      ptr_ = nullptr;
    }
  }

 private:
  T* ptr_ = nullptr;
};

// ---- 字符串编码 ----
std::wstring ToWide(const std::string& utf8);
std::string ToUtf8(const std::wstring& text);
std::wstring TrimW(const std::wstring& s);
std::wstring LowerW(const std::wstring& s);
bool HasPrefixIW(const std::wstring& s, const std::wstring& prefix);
bool StartsWithW(const std::wstring& s, const std::wstring& prefix);

// ---- 路径 / 文件 ----
std::wstring GetExeDir();  // 不含末尾反斜杠
std::wstring JoinPath(const std::wstring& dir, const std::wstring& name);
bool FileExistsW(const std::wstring& path);
bool EnsureDirectory(const std::wstring& path);
bool ReadFileUtf8(const std::wstring& path, std::string& out);
bool WriteFileUtf8(const std::wstring& path, const std::string& data);

// ---- 命令行 ----
// 按 CommandLineToArgvW 的解析规则转义单个参数（必要时加引号）。
std::wstring QuoteArg(const std::wstring& arg);

// ---- 时间 / 金额 / 时长 ----
int64_t NowUnix();
// 解析 RFC3339/ISO8601 时间（如 2026-12-13T11:00:00+08:00 或 ...Z），失败返回 0。
int64_t ParseIso8601Utc(const std::wstring& text);
std::wstring FormatMoneyW(int64_t cents);      // ¥12.34
std::wstring FormatCentsW(int64_t cents);      // 12.34（不带符号，用于表格）
std::wstring FormatDurationW(int64_t seconds); // 00:00 或 1:02:03
bool IsDigitsW(const std::wstring& s);

// ---- 错误文本 ----
std::wstring FormatWin32Error(DWORD code);

}  // namespace cg
