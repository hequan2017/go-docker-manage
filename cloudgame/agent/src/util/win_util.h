// Windows 通用小工具：错误码字符串化、时间戳、UTF 转换。
#pragma once

#include <cstdint>
#include <string>

namespace cg {
namespace win {

// long 形式的 HRESULT 转可读字符串（系统消息 + 十六进制码）
std::string HResultToString(long hr);
// GetLastError() 转可读字符串
std::string LastErrorString();
std::string LastErrorString(unsigned long code);
// 宽字符（UTF-16）转 UTF-8；空指针返回空串
std::string Utf16ToUtf8(const wchar_t* w);
std::wstring Utf8ToUtf16(const std::string& s);

// 单调时钟（毫秒/微秒），用于统计耗时
int64_t NowMs();
int64_t NowUs();
// 墙上时钟毫秒（Unix 纪元），用于 json 消息里的 t
int64_t WallMs();

// 毫秒数据转可读容量
std::string HumanBytes(uint64_t bytes);

}  // namespace win
}  // namespace cg
