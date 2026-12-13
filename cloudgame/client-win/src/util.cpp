#include "util.h"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <ctime>
#include <cwchar>
#include <cwctype>

namespace cg {
namespace {

constexpr size_t kMaxConfigFile = 1u * 1024u * 1024u;

// 公历日期 → 距 1970-01-01 的天数（Howard Hinnant 算法，避免依赖 CRT 时区函数）。
int64_t DaysFromCivil(int64_t y, unsigned m, unsigned d) {
  y -= (m <= 2) ? 1 : 0;
  const int64_t era = (y >= 0 ? y : y - 399) / 400;
  const unsigned yoe = static_cast<unsigned>(y - era * 400);
  const unsigned doy = (153u * (m + (m > 2 ? -3u : 9u)) + 2u) / 5u + d - 1u;
  const unsigned doe = yoe * 365u + yoe / 4u - yoe / 100u + doy;
  return era * 146097 + static_cast<int64_t>(doe) - 719468;
}

bool ParseFixedDigits(const std::wstring& s, size_t& pos, int count, int& out) {
  if (pos + static_cast<size_t>(count) > s.size()) return false;
  int v = 0;
  for (int i = 0; i < count; ++i) {
    wchar_t c = s[pos + i];
    if (c < L'0' || c > L'9') return false;
    v = v * 10 + (c - L'0');
  }
  pos += static_cast<size_t>(count);
  out = v;
  return true;
}

}  // namespace

std::wstring ToWide(const std::string& utf8) {
  if (utf8.empty()) return std::wstring();
  int need = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, utf8.c_str(),
                                 static_cast<int>(utf8.size()), nullptr, 0);
  UINT cp = CP_UTF8;
  DWORD flags = MB_ERR_INVALID_CHARS;
  if (need <= 0) {
    // 非法 UTF-8 时退回系统代码页，避免整段文本丢失。
    cp = CP_ACP;
    flags = 0;
    need = MultiByteToWideChar(cp, flags, utf8.c_str(), static_cast<int>(utf8.size()), nullptr, 0);
    if (need <= 0) return std::wstring();
  }
  std::wstring out(static_cast<size_t>(need), L'\0');
  int written = MultiByteToWideChar(cp, flags, utf8.c_str(), static_cast<int>(utf8.size()),
                                    &out[0], need);
  if (written <= 0) return std::wstring();
  out.resize(static_cast<size_t>(written));
  return out;
}

std::string ToUtf8(const std::wstring& text) {
  if (text.empty()) return std::string();
  int need = WideCharToMultiByte(CP_UTF8, 0, text.c_str(), static_cast<int>(text.size()),
                                 nullptr, 0, nullptr, nullptr);
  if (need <= 0) return std::string();
  std::string out(static_cast<size_t>(need), '\0');
  int written = WideCharToMultiByte(CP_UTF8, 0, text.c_str(), static_cast<int>(text.size()),
                                    &out[0], need, nullptr, nullptr);
  if (written <= 0) return std::string();
  out.resize(static_cast<size_t>(written));
  return out;
}

std::wstring TrimW(const std::wstring& s) {
  size_t begin = 0;
  size_t end = s.size();
  while (begin < end && iswspace(static_cast<wint_t>(s[begin]))) ++begin;
  while (end > begin && iswspace(static_cast<wint_t>(s[end - 1]))) --end;
  return s.substr(begin, end - begin);
}

std::wstring LowerW(const std::wstring& s) {
  std::wstring out = s;
  for (auto& c : out) {
    c = static_cast<wchar_t>(towlower(static_cast<wint_t>(c)));
  }
  return out;
}

bool HasPrefixIW(const std::wstring& s, const std::wstring& prefix) {
  if (s.size() < prefix.size()) return false;
  return LowerW(s.substr(0, prefix.size())) == LowerW(prefix);
}

bool StartsWithW(const std::wstring& s, const std::wstring& prefix) {
  if (s.size() < prefix.size()) return false;
  return s.compare(0, prefix.size(), prefix) == 0;
}

std::wstring GetExeDir() {
  std::vector<wchar_t> buf(MAX_PATH);
  for (;;) {
    DWORD n = GetModuleFileNameW(nullptr, buf.data(), static_cast<DWORD>(buf.size()));
    if (n == 0) return std::wstring();
    if (n < buf.size() - 1) {
      std::wstring path(buf.data(), n);
      size_t slash = path.find_last_of(L"\\/");
      if (slash == std::wstring::npos) return std::wstring();
      return path.substr(0, slash);
    }
    buf.resize(buf.size() * 2);
    if (buf.size() > 32768) return std::wstring();
  }
}

std::wstring JoinPath(const std::wstring& dir, const std::wstring& name) {
  if (dir.empty()) return name;
  wchar_t last = dir.back();
  if (last == L'\\' || last == L'/') return dir + name;
  return dir + L"\\" + name;
}

bool FileExistsW(const std::wstring& path) {
  if (path.empty()) return false;
  DWORD attr = GetFileAttributesW(path.c_str());
  return attr != INVALID_FILE_ATTRIBUTES && (attr & FILE_ATTRIBUTE_DIRECTORY) == 0;
}

bool EnsureDirectory(const std::wstring& path) {
  if (path.empty()) return false;
  DWORD attr = GetFileAttributesW(path.c_str());
  if (attr != INVALID_FILE_ATTRIBUTES && (attr & FILE_ATTRIBUTE_DIRECTORY)) return true;
  // 逐级创建，容忍 “已存在”。
  std::wstring current;
  for (size_t i = 0; i < path.size(); ++i) {
    current.push_back(path[i]);
    bool boundary = (i + 1 == path.size()) || path[i] == L'\\' || path[i] == L'/';
    if (!boundary) continue;
    if (current.size() >= 2 && current[1] == L':') {
      // 盘符根（C:）跳过
      if (current.size() == 2) continue;
    }
    if (current.back() == L'\\' || current.back() == L'/') {
      if (current.size() <= 1) continue;
    }
    CreateDirectoryW(current.c_str(), nullptr);
  }
  attr = GetFileAttributesW(path.c_str());
  return attr != INVALID_FILE_ATTRIBUTES && (attr & FILE_ATTRIBUTE_DIRECTORY) != 0;
}

bool ReadFileUtf8(const std::wstring& path, std::string& out) {
  HANDLE h = CreateFileW(path.c_str(), GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr,
                         OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
  if (h == INVALID_HANDLE_VALUE) return false;
  LARGE_INTEGER size{};
  if (!GetFileSizeEx(h, &size) || size.QuadPart < 0 ||
      static_cast<uint64_t>(size.QuadPart) > kMaxConfigFile) {
    CloseHandle(h);
    return false;
  }
  out.clear();
  out.resize(static_cast<size_t>(size.QuadPart));
  DWORD total = 0;
  bool ok = true;
  while (total < out.size()) {
    DWORD read = 0;
    DWORD want = static_cast<DWORD>(std::min<size_t>(out.size() - total, 64 * 1024));
    if (!ReadFile(h, &out[total], want, &read, nullptr)) {
      ok = false;
      break;
    }
    if (read == 0) break;
    total += read;
  }
  CloseHandle(h);
  if (!ok) return false;
  out.resize(total);
  // 去掉 UTF-8 BOM
  if (out.size() >= 3 && static_cast<unsigned char>(out[0]) == 0xEF &&
      static_cast<unsigned char>(out[1]) == 0xBB && static_cast<unsigned char>(out[2]) == 0xBF) {
    out.erase(0, 3);
  }
  return true;
}

bool WriteFileUtf8(const std::wstring& path, const std::string& data) {
  HANDLE h = CreateFileW(path.c_str(), GENERIC_WRITE, 0, nullptr, CREATE_ALWAYS,
                         FILE_ATTRIBUTE_NORMAL, nullptr);
  if (h == INVALID_HANDLE_VALUE) return false;
  DWORD written = 0;
  size_t offset = 0;
  bool ok = true;
  while (offset < data.size()) {
    DWORD want = static_cast<DWORD>(std::min<size_t>(data.size() - offset, 64 * 1024));
    if (!WriteFile(h, data.data() + offset, want, &written, nullptr) || written == 0) {
      ok = false;
      break;
    }
    offset += written;
  }
  CloseHandle(h);
  return ok;
}

std::wstring QuoteArg(const std::wstring& arg) {
  bool needQuote = arg.empty() || arg.find_first_of(L" \t\n\v\"") != std::wstring::npos;
  if (!needQuote) return arg;

  std::wstring out;
  out.reserve(arg.size() + 8);
  out.push_back(L'"');
  size_t i = 0;
  while (i < arg.size()) {
    size_t backslashes = 0;
    while (i < arg.size() && arg[i] == L'\\') {
      ++i;
      ++backslashes;
    }
    if (i == arg.size()) {
      // 结尾反斜杠必须加倍，避免转义右引号。
      out.append(backslashes * 2, L'\\');
      break;
    }
    if (arg[i] == L'"') {
      out.append(backslashes * 2 + 1, L'\\');
      out.push_back(L'"');
    } else {
      out.append(backslashes, L'\\');
      out.push_back(arg[i]);
    }
    ++i;
  }
  out.push_back(L'"');
  return out;
}

int64_t NowUnix() {
  return static_cast<int64_t>(std::time(nullptr));
}

int64_t ParseIso8601Utc(const std::wstring& text) {
  std::wstring s = TrimW(text);
  if (s.size() < 19) return 0;
  size_t pos = 0;
  int year = 0, month = 0, day = 0, hour = 0, minute = 0, second = 0;
  if (!ParseFixedDigits(s, pos, 4, year)) return 0;
  if (pos >= s.size() || s[pos] != L'-') return 0;
  ++pos;
  if (!ParseFixedDigits(s, pos, 2, month)) return 0;
  if (pos >= s.size() || s[pos] != L'-') return 0;
  ++pos;
  if (!ParseFixedDigits(s, pos, 2, day)) return 0;
  if (pos >= s.size()) return 0;
  if (s[pos] == L'T' || s[pos] == L't' || s[pos] == L' ') ++pos;
  if (!ParseFixedDigits(s, pos, 2, hour)) return 0;
  if (pos >= s.size() || s[pos] != L':') return 0;
  ++pos;
  if (!ParseFixedDigits(s, pos, 2, minute)) return 0;
  if (pos >= s.size() || s[pos] != L':') return 0;
  ++pos;
  if (!ParseFixedDigits(s, pos, 2, second)) return 0;
  // 可选小数秒
  if (pos < s.size() && (s[pos] == L'.' || s[pos] == L',')) {
    ++pos;
    while (pos < s.size() && s[pos] >= L'0' && s[pos] <= L'9') ++pos;
  }
  if (month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || second > 60) {
    return 0;
  }
  int offsetSeconds = 0;
  if (pos < s.size()) {
    wchar_t c = s[pos];
    if (c == L'Z' || c == L'z') {
      ++pos;
    } else if (c == L'+' || c == L'-') {
      int sign = (c == L'-') ? -1 : 1;
      ++pos;
      int oh = 0, om = 0;
      if (!ParseFixedDigits(s, pos, 2, oh)) return 0;
      if (pos < s.size() && s[pos] == L':') ++pos;
      if (!ParseFixedDigits(s, pos, 2, om)) return 0;
      offsetSeconds = sign * (oh * 3600 + om * 60);
    } else {
      return 0;
    }
  }
  int64_t days = DaysFromCivil(year, static_cast<unsigned>(month), static_cast<unsigned>(day));
  int64_t epoch = days * 86400 + hour * 3600 + minute * 60 + second - offsetSeconds;
  return epoch > 0 ? epoch : 0;
}

std::wstring FormatMoneyW(int64_t cents) {
  wchar_t buf[64];
  bool negative = cents < 0;
  int64_t absCents = negative ? -cents : cents;
  std::swprintf(buf, sizeof(buf) / sizeof(buf[0]), negative ? L"-¥%lld.%02lld" : L"¥%lld.%02lld",
                static_cast<long long>(absCents / 100), static_cast<long long>(absCents % 100));
  return std::wstring(buf);
}

std::wstring FormatCentsW(int64_t cents) {
  wchar_t buf[64];
  bool negative = cents < 0;
  int64_t absCents = negative ? -cents : cents;
  std::swprintf(buf, sizeof(buf) / sizeof(buf[0]), negative ? L"-%lld.%02lld" : L"%lld.%02lld",
                static_cast<long long>(absCents / 100), static_cast<long long>(absCents % 100));
  return std::wstring(buf);
}

std::wstring FormatDurationW(int64_t seconds) {
  if (seconds < 0) seconds = 0;
  int64_t hours = seconds / 3600;
  int64_t minutes = (seconds % 3600) / 60;
  int64_t secs = seconds % 60;
  wchar_t buf[64];
  if (hours > 0) {
    std::swprintf(buf, sizeof(buf) / sizeof(buf[0]), L"%lld:%02lld:%02lld",
                  static_cast<long long>(hours), static_cast<long long>(minutes),
                  static_cast<long long>(secs));
  } else {
    std::swprintf(buf, sizeof(buf) / sizeof(buf[0]), L"%02lld:%02lld",
                  static_cast<long long>(minutes), static_cast<long long>(secs));
  }
  return std::wstring(buf);
}

bool IsDigitsW(const std::wstring& s) {
  if (s.empty()) return false;
  for (wchar_t c : s) {
    if (c < L'0' || c > L'9') return false;
  }
  return true;
}

std::wstring FormatWin32Error(DWORD code) {
  LPWSTR buffer = nullptr;
  DWORD n = FormatMessageW(FORMAT_MESSAGE_ALLOCATE_BUFFER | FORMAT_MESSAGE_FROM_SYSTEM |
                               FORMAT_MESSAGE_IGNORE_INSERTS,
                           nullptr, code, MAKELANGID(LANG_NEUTRAL, SUBLANG_DEFAULT),
                           reinterpret_cast<LPWSTR>(&buffer), 0, nullptr);
  std::wstring message;
  if (n > 0 && buffer) {
    message.assign(buffer, n);
    LocalFree(buffer);
    while (!message.empty() && (message.back() == L'\r' || message.back() == L'\n' ||
                                 message.back() == L' ')) {
      message.pop_back();
    }
  }
  wchar_t codeBuf[32];
  std::swprintf(codeBuf, sizeof(codeBuf) / sizeof(codeBuf[0]), L"%lu", static_cast<unsigned long>(code));
  if (message.empty()) return std::wstring(L"错误 ") + codeBuf;
  return std::wstring(L"错误 ") + codeBuf + L"：" + message;
}

}  // namespace cg
