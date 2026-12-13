#include "json.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>

namespace cg {
namespace json {
namespace {

constexpr int kMaxDepth = 64;
constexpr size_t kMaxInput = 8u * 1024u * 1024u;  // 8MB，防御异常超长响应

// 追加一个 UTF-8 编码的码点。
void AppendUtf8(uint32_t cp, std::string& out) {
  if (cp <= 0x7F) {
    out.push_back(static_cast<char>(cp));
  } else if (cp <= 0x7FF) {
    out.push_back(static_cast<char>(0xC0 | (cp >> 6)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else if (cp <= 0xFFFF) {
    out.push_back(static_cast<char>(0xE0 | (cp >> 12)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  } else {
    out.push_back(static_cast<char>(0xF0 | (cp >> 18)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 12) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
    out.push_back(static_cast<char>(0x80 | (cp & 0x3F)));
  }
}

int HexValue(char c) {
  if (c >= '0' && c <= '9') return c - '0';
  if (c >= 'a' && c <= 'f') return c - 'a' + 10;
  if (c >= 'A' && c <= 'F') return c - 'A' + 10;
  return -1;
}

class Parser {
 public:
  Parser(const std::string& text) : text_(text) {}

  bool ParseDocument(Value& out, std::string& err) {
    if (text_.size() > kMaxInput) {
      err = "JSON 数据过大（超过 8MB）";
      return false;
    }
    SkipSpace();
    Value v;
    if (!ParseValue(v, 0)) {
      err = ErrorMessage();
      return false;
    }
    SkipSpace();
    if (pos_ != text_.size()) {
      Fail("JSON 末尾存在多余内容");
      err = ErrorMessage();
      return false;
    }
    out = std::move(v);
    return true;
  }

 private:
  bool Fail(const char* msg) {
    if (error_.empty()) {
      error_ = msg;
      errorPos_ = pos_;
    }
    return false;
  }

  std::string ErrorMessage() const {
    std::string msg = error_.empty() ? "JSON 解析失败" : error_;
    size_t line = 1, col = 1;
    for (size_t i = 0; i < errorPos_ && i < text_.size(); ++i) {
      if (text_[i] == '\n') {
        ++line;
        col = 1;
      } else {
        ++col;
      }
    }
    char buf[64];
    std::snprintf(buf, sizeof(buf), "（第 %zu 行第 %zu 列，偏移 %zu）", line, col, errorPos_);
    return msg + buf;
  }

  void SkipSpace() {
    while (pos_ < text_.size()) {
      char c = text_[pos_];
      if (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
        ++pos_;
      } else {
        break;
      }
    }
  }

  bool ParseValue(Value& out, int depth) {
    if (depth > kMaxDepth) return Fail("JSON 嵌套层数过深");
    SkipSpace();
    if (pos_ >= text_.size()) return Fail("JSON 内容不完整");
    char c = text_[pos_];
    switch (c) {
      case '{':
        return ParseObject(out, depth);
      case '[':
        return ParseArray(out, depth);
      case '"': {
        std::string s;
        if (!ParseString(s)) return false;
        out = Value::MakeString(std::move(s));
        return true;
      }
      case 't':
        if (text_.compare(pos_, 4, "true") == 0) {
          pos_ += 4;
          out = Value::MakeBool(true);
          return true;
        }
        return Fail("非法的字面量（期望 true）");
      case 'f':
        if (text_.compare(pos_, 5, "false") == 0) {
          pos_ += 5;
          out = Value::MakeBool(false);
          return true;
        }
        return Fail("非法的字面量（期望 false）");
      case 'n':
        if (text_.compare(pos_, 4, "null") == 0) {
          pos_ += 4;
          out = Value();
          return true;
        }
        return Fail("非法的字面量（期望 null）");
      default:
        return ParseNumber(out);
    }
  }

  bool ParseObject(Value& out, int depth) {
    ++pos_;  // '{'
    out = Value::MakeObject();
    SkipSpace();
    if (pos_ < text_.size() && text_[pos_] == '}') {
      ++pos_;
      return true;
    }
    while (true) {
      SkipSpace();
      if (pos_ >= text_.size() || text_[pos_] != '"') return Fail("对象键必须是字符串");
      std::string key;
      if (!ParseString(key)) return false;
      SkipSpace();
      if (pos_ >= text_.size() || text_[pos_] != ':') return Fail("对象键后缺少冒号");
      ++pos_;
      Value v;
      if (!ParseValue(v, depth + 1)) return false;
      out.Set(key, std::move(v));
      SkipSpace();
      if (pos_ >= text_.size()) return Fail("对象未闭合");
      if (text_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (text_[pos_] == '}') {
        ++pos_;
        return true;
      }
      return Fail("对象成员之间缺少逗号");
    }
  }

  bool ParseArray(Value& out, int depth) {
    ++pos_;  // '['
    out = Value::MakeArray();
    SkipSpace();
    if (pos_ < text_.size() && text_[pos_] == ']') {
      ++pos_;
      return true;
    }
    while (true) {
      Value v;
      if (!ParseValue(v, depth + 1)) return false;
      out.Push(std::move(v));
      SkipSpace();
      if (pos_ >= text_.size()) return Fail("数组未闭合");
      if (text_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (text_[pos_] == ']') {
        ++pos_;
        return true;
      }
      return Fail("数组元素之间缺少逗号");
    }
  }

  bool ParseString(std::string& out) {
    ++pos_;  // '"'
    out.clear();
    while (pos_ < text_.size()) {
      unsigned char c = static_cast<unsigned char>(text_[pos_]);
      if (c == '"') {
        ++pos_;
        return true;
      }
      if (c == '\\') {
        ++pos_;
        if (pos_ >= text_.size()) return Fail("字符串转义不完整");
        char e = text_[pos_++];
        switch (e) {
          case '"': out.push_back('"'); break;
          case '\\': out.push_back('\\'); break;
          case '/': out.push_back('/'); break;
          case 'b': out.push_back('\b'); break;
          case 'f': out.push_back('\f'); break;
          case 'n': out.push_back('\n'); break;
          case 'r': out.push_back('\r'); break;
          case 't': out.push_back('\t'); break;
          case 'u': {
            uint32_t cp = 0;
            if (!ParseHex4(cp)) return false;
            if (cp >= 0xD800 && cp <= 0xDBFF) {
              // 高代理项必须紧跟 \uDC00-\uDFFF 的低代理项。
              uint32_t low = 0;
              if (pos_ + 1 < text_.size() && text_[pos_] == '\\' && text_[pos_ + 1] == 'u') {
                pos_ += 2;
                if (!ParseHex4(low)) return false;
                if (low >= 0xDC00 && low <= 0xDFFF) {
                  cp = 0x10000 + ((cp - 0xD800) << 10) + (low - 0xDC00);
                } else {
                  cp = 0xFFFD;
                }
              } else {
                cp = 0xFFFD;
              }
            } else if (cp >= 0xDC00 && cp <= 0xDFFF) {
              cp = 0xFFFD;  // 孤立低代理项
            }
            AppendUtf8(cp, out);
            break;
          }
          default:
            return Fail("字符串中存在非法转义字符");
        }
        continue;
      }
      if (c < 0x20) return Fail("字符串中存在未转义的控制字符");
      // 直接透传 UTF-8 字节（服务端返回的是合法 UTF-8）。
      out.push_back(static_cast<char>(c));
      ++pos_;
    }
    return Fail("字符串未闭合");
  }

  bool ParseHex4(uint32_t& out) {
    if (pos_ + 4 > text_.size()) return Fail("\\u 转义不足 4 位");
    uint32_t v = 0;
    for (int i = 0; i < 4; ++i) {
      int h = HexValue(text_[pos_ + i]);
      if (h < 0) return Fail("\\u 转义包含非十六进制字符");
      v = (v << 4) | static_cast<uint32_t>(h);
    }
    pos_ += 4;
    out = v;
    return true;
  }

  bool ParseNumber(Value& out) {
    const char* start = text_.c_str() + pos_;
    char* end = nullptr;
    double v = std::strtod(start, &end);
    if (end == start) return Fail("非法的数字");
    size_t consumed = static_cast<size_t>(end - start);
    // JSON 数字不允许前导 '+'、'.5'、'01' 等写法，做一次轻量校验。
    size_t i = 0;
    if (start[i] == '-') ++i;
    if (i >= consumed) return Fail("非法的数字");
    if (start[i] == '0') {
      ++i;
      if (i < consumed && start[i] >= '0' && start[i] <= '9') return Fail("数字不允许前导零");
    } else if (start[i] >= '1' && start[i] <= '9') {
      while (i < consumed && start[i] >= '0' && start[i] <= '9') ++i;
    } else {
      return Fail("非法的数字");
    }
    if (i < consumed && start[i] == '.') {
      ++i;
      size_t digits = 0;
      while (i < consumed && start[i] >= '0' && start[i] <= '9') {
        ++i;
        ++digits;
      }
      if (digits == 0) return Fail("小数点后缺少数字");
    }
    if (i < consumed && (start[i] == 'e' || start[i] == 'E')) {
      ++i;
      if (i < consumed && (start[i] == '+' || start[i] == '-')) ++i;
      size_t digits = 0;
      while (i < consumed && start[i] >= '0' && start[i] <= '9') {
        ++i;
        ++digits;
      }
      if (digits == 0) return Fail("指数部分缺少数字");
    }
    if (i != consumed) return Fail("数字格式非法");
    pos_ += consumed;
    out = Value::MakeNumber(v);
    return true;
  }

  const std::string& text_;
  size_t pos_ = 0;
  std::string error_;
  size_t errorPos_ = 0;
};

void EscapeTo(const std::string& s, std::string& out) {
  out.push_back('"');
  for (unsigned char c : s) {
    switch (c) {
      case '"': out += "\\\""; break;
      case '\\': out += "\\\\"; break;
      case '\b': out += "\\b"; break;
      case '\f': out += "\\f"; break;
      case '\n': out += "\\n"; break;
      case '\r': out += "\\r"; break;
      case '\t': out += "\\t"; break;
      default:
        if (c < 0x20) {
          char buf[8];
          std::snprintf(buf, sizeof(buf), "\\u%04x", c);
          out += buf;
        } else {
          out.push_back(static_cast<char>(c));
        }
    }
  }
  out.push_back('"');
}

void NumberTo(const Value& v, std::string& out) {
  double d = v.AsNumber();
  if (std::isfinite(d) && d == std::floor(d) && std::fabs(d) < 9.0e15) {
    char buf[32];
    std::snprintf(buf, sizeof(buf), "%lld", static_cast<long long>(d));
    out += buf;
  } else {
    char buf[40];
    std::snprintf(buf, sizeof(buf), "%.17g", d);
    out += buf;
  }
}

void StringifyTo(const Value& v, std::string& out) {
  switch (v.type()) {
    case Type::Null:
      out += "null";
      break;
    case Type::Bool:
      out += v.AsBool() ? "true" : "false";
      break;
    case Type::Number:
      NumberTo(v, out);
      break;
    case Type::String:
      EscapeTo(v.AsString(), out);
      break;
    case Type::Array: {
      out.push_back('[');
      bool first = true;
      for (const auto& item : v.items()) {
        if (!first) out.push_back(',');
        first = false;
        StringifyTo(item, out);
      }
      out.push_back(']');
      break;
    }
    case Type::Object: {
      out.push_back('{');
      bool first = true;
      for (const auto& kv : v.members()) {
        if (!first) out.push_back(',');
        first = false;
        EscapeTo(kv.first, out);
        out.push_back(':');
        StringifyTo(kv.second, out);
      }
      out.push_back('}');
      break;
    }
  }
}

}  // namespace

Value Value::MakeBool(bool v) {
  Value out;
  out.type_ = Type::Bool;
  out.bool_ = v;
  return out;
}

Value Value::MakeNumber(double v) {
  Value out;
  out.type_ = Type::Number;
  out.number_ = v;
  return out;
}

Value Value::MakeString(std::string v) {
  Value out;
  out.type_ = Type::String;
  out.string_ = std::move(v);
  return out;
}

Value Value::MakeArray() {
  Value out;
  out.type_ = Type::Array;
  return out;
}

Value Value::MakeObject() {
  Value out;
  out.type_ = Type::Object;
  return out;
}

bool Value::AsBool(bool def) const {
  if (type_ == Type::Bool) return bool_;
  return def;
}

double Value::AsNumber(double def) const {
  if (type_ == Type::Number) return number_;
  return def;
}

int64_t Value::AsInt64(int64_t def) const {
  if (type_ != Type::Number) return def;
  if (!std::isfinite(number_)) return def;
  if (number_ >= 9.0e18 || number_ <= -9.0e18) return def;
  return static_cast<int64_t>(std::llround(number_));
}

const std::string& Value::AsString() const {
  static const std::string kEmpty;
  if (type_ == Type::String) return string_;
  return kEmpty;
}

const Value* Value::Find(const std::string& key) const {
  if (type_ != Type::Object) return nullptr;
  for (const auto& kv : members_) {
    if (kv.first == key) return &kv.second;
  }
  return nullptr;
}

Value* Value::FindMutable(const std::string& key) {
  if (type_ != Type::Object) return nullptr;
  for (auto& kv : members_) {
    if (kv.first == key) return &kv.second;
  }
  return nullptr;
}

std::string Value::GetString(const std::string& key, const std::string& def) const {
  const Value* v = Find(key);
  if (!v || !v->IsString()) return def;
  return v->AsString();
}

int64_t Value::GetInt64(const std::string& key, int64_t def) const {
  const Value* v = Find(key);
  if (!v) return def;
  return v->AsInt64(def);
}

double Value::GetDouble(const std::string& key, double def) const {
  const Value* v = Find(key);
  if (!v) return def;
  return v->AsNumber(def);
}

bool Value::GetBool(const std::string& key, bool def) const {
  const Value* v = Find(key);
  if (!v) return def;
  return v->AsBool(def);
}

void Value::Set(const std::string& key, Value v) {
  if (type_ != Type::Object) {
    type_ = Type::Object;
    items_.clear();
  }
  for (auto& kv : members_) {
    if (kv.first == key) {
      kv.second = std::move(v);
      return;
    }
  }
  members_.emplace_back(key, std::move(v));
}

void Value::Push(Value v) {
  if (type_ != Type::Array) {
    type_ = Type::Array;
    members_.clear();
    string_.clear();
  }
  items_.push_back(std::move(v));
}

bool Parse(const std::string& text, Value& out, std::string& err) {
  Parser parser(text);
  return parser.ParseDocument(out, err);
}

std::string Stringify(const Value& v) {
  std::string out;
  out.reserve(256);
  StringifyTo(v, out);
  return out;
}

std::string Escape(const std::string& s) {
  std::string out;
  out.reserve(s.size() + 8);
  EscapeTo(s, out);
  return out;
}

}  // namespace json
}  // namespace cg
