#include "util/json.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>

namespace cg {
namespace json {
namespace {

constexpr int kMaxDepth = 64;

void AppendUtf8(uint32_t code_point, std::string* out) {
  if (code_point <= 0x7F) {
    out->push_back(static_cast<char>(code_point));
  } else if (code_point <= 0x7FF) {
    out->push_back(static_cast<char>(0xC0 | (code_point >> 6)));
    out->push_back(static_cast<char>(0x80 | (code_point & 0x3F)));
  } else if (code_point <= 0xFFFF) {
    out->push_back(static_cast<char>(0xE0 | (code_point >> 12)));
    out->push_back(static_cast<char>(0x80 | ((code_point >> 6) & 0x3F)));
    out->push_back(static_cast<char>(0x80 | (code_point & 0x3F)));
  } else {
    out->push_back(static_cast<char>(0xF0 | (code_point >> 18)));
    out->push_back(static_cast<char>(0x80 | ((code_point >> 12) & 0x3F)));
    out->push_back(static_cast<char>(0x80 | ((code_point >> 6) & 0x3F)));
    out->push_back(static_cast<char>(0x80 | (code_point & 0x3F)));
  }
}

class Parser {
 public:
  explicit Parser(const std::string& text) : text_(text) {}

  bool ParseDocument(Value* out, std::string* error) {
    SkipSpace();
    if (!ParseValue(out, 0, error)) return false;
    SkipSpace();
    if (pos_ != text_.size()) return Fail("JSON 末尾有多余字符", error);
    return true;
  }

 private:
  bool Fail(const std::string& message, std::string* error) {
    if (error) *error = message + "（偏移 " + std::to_string(pos_) + "）";
    return false;
  }

  void SkipSpace() {
    while (pos_ < text_.size()) {
      const char c = text_[pos_];
      if (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
        ++pos_;
      } else {
        break;
      }
    }
  }

  bool ParseValue(Value* out, int depth, std::string* error) {
    if (depth > kMaxDepth) return Fail("JSON 嵌套过深", error);
    if (pos_ >= text_.size()) return Fail("JSON 意外结束", error);
    const char c = text_[pos_];
    switch (c) {
      case '{':
        return ParseObject(out, depth, error);
      case '[':
        return ParseArray(out, depth, error);
      case '"': {
        std::string value;
        if (!ParseString(&value, error)) return false;
        *out = Value(std::move(value));
        return true;
      }
      case 't':
        return ParseLiteral("true", Value(true), out, error);
      case 'f':
        return ParseLiteral("false", Value(false), out, error);
      case 'n':
        return ParseLiteral("null", Value(), out, error);
      default:
        return ParseNumber(out, error);
    }
  }

  bool ParseLiteral(const char* literal, Value value, Value* out, std::string* error) {
    const size_t length = std::strlen(literal);
    if (text_.compare(pos_, length, literal) != 0) return Fail("非法字面量", error);
    pos_ += length;
    *out = std::move(value);
    return true;
  }

  bool ParseNumber(Value* out, std::string* error) {
    const size_t start = pos_;
    if (pos_ < text_.size() && (text_[pos_] == '-' || text_[pos_] == '+')) ++pos_;
    while (pos_ < text_.size()) {
      const char c = text_[pos_];
      if ((c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-') {
        ++pos_;
      } else {
        break;
      }
    }
    if (pos_ == start) return Fail("非法数字", error);
    const std::string number = text_.substr(start, pos_ - start);
    char* end = nullptr;
    const double value = std::strtod(number.c_str(), &end);
    if (end == nullptr || end != number.c_str() + number.size()) return Fail("非法数字", error);
    *out = Value(value);
    return true;
  }

  bool ParseHex4(uint32_t* out, std::string* error) {
    if (pos_ + 4 > text_.size()) return Fail("\\u 转义不完整", error);
    uint32_t value = 0;
    for (int i = 0; i < 4; ++i) {
      const char c = text_[pos_ + i];
      uint32_t digit = 0;
      if (c >= '0' && c <= '9') {
        digit = static_cast<uint32_t>(c - '0');
      } else if (c >= 'a' && c <= 'f') {
        digit = static_cast<uint32_t>(c - 'a' + 10);
      } else if (c >= 'A' && c <= 'F') {
        digit = static_cast<uint32_t>(c - 'A' + 10);
      } else {
        return Fail("非法 \\u 转义", error);
      }
      value = (value << 4) | digit;
    }
    pos_ += 4;
    *out = value;
    return true;
  }

  bool ParseString(std::string* out, std::string* error) {
    if (pos_ >= text_.size() || text_[pos_] != '"') return Fail("期望字符串", error);
    ++pos_;
    out->clear();
    while (pos_ < text_.size()) {
      const unsigned char c = static_cast<unsigned char>(text_[pos_]);
      if (c == '"') {
        ++pos_;
        return true;
      }
      if (c == '\\') {
        ++pos_;
        if (pos_ >= text_.size()) return Fail("转义不完整", error);
        const char escape = text_[pos_++];
        switch (escape) {
          case '"': out->push_back('"'); break;
          case '\\': out->push_back('\\'); break;
          case '/': out->push_back('/'); break;
          case 'b': out->push_back('\b'); break;
          case 'f': out->push_back('\f'); break;
          case 'n': out->push_back('\n'); break;
          case 'r': out->push_back('\r'); break;
          case 't': out->push_back('\t'); break;
          case 'u': {
            uint32_t code_point = 0;
            if (!ParseHex4(&code_point, error)) return false;
            if (code_point >= 0xD800 && code_point <= 0xDBFF) {
              // 代理对：后面应是 \uDC00..\uDFFF
              if (pos_ + 1 < text_.size() && text_[pos_] == '\\' && text_[pos_ + 1] == 'u') {
                pos_ += 2;
                uint32_t low = 0;
                if (!ParseHex4(&low, error)) return false;
                if (low >= 0xDC00 && low <= 0xDFFF) {
                  code_point = 0x10000 + ((code_point - 0xD800) << 10) + (low - 0xDC00);
                } else {
                  code_point = 0xFFFD;
                }
              } else {
                code_point = 0xFFFD;
              }
            } else if (code_point >= 0xDC00 && code_point <= 0xDFFF) {
              code_point = 0xFFFD;
            }
            AppendUtf8(code_point, out);
            break;
          }
          default:
            return Fail("未知转义字符", error);
        }
        continue;
      }
      if (c < 0x20) return Fail("字符串含未转义控制字符", error);
      out->push_back(static_cast<char>(c));
      ++pos_;
    }
    return Fail("字符串未闭合", error);
  }

  bool ParseArray(Value* out, int depth, std::string* error) {
    ++pos_;  // [
    *out = Value::MakeArray();
    SkipSpace();
    if (pos_ < text_.size() && text_[pos_] == ']') {
      ++pos_;
      return true;
    }
    while (true) {
      SkipSpace();
      Value value;
      if (!ParseValue(&value, depth + 1, error)) return false;
      out->Push(std::move(value));
      SkipSpace();
      if (pos_ >= text_.size()) return Fail("数组未闭合", error);
      if (text_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (text_[pos_] == ']') {
        ++pos_;
        return true;
      }
      return Fail("数组元素之间缺少逗号", error);
    }
  }

  bool ParseObject(Value* out, int depth, std::string* error) {
    ++pos_;  // {
    *out = Value::MakeObject();
    SkipSpace();
    if (pos_ < text_.size() && text_[pos_] == '}') {
      ++pos_;
      return true;
    }
    while (true) {
      SkipSpace();
      std::string key;
      if (!ParseString(&key, error)) return false;
      SkipSpace();
      if (pos_ >= text_.size() || text_[pos_] != ':') return Fail("对象成员缺少冒号", error);
      ++pos_;
      SkipSpace();
      Value value;
      if (!ParseValue(&value, depth + 1, error)) return false;
      out->Set(key, std::move(value));
      SkipSpace();
      if (pos_ >= text_.size()) return Fail("对象未闭合", error);
      if (text_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (text_[pos_] == '}') {
        ++pos_;
        return true;
      }
      return Fail("对象成员之间缺少逗号", error);
    }
  }

  const std::string& text_;
  size_t pos_ = 0;
};

}  // namespace

Value Value::MakeObject() {
  Value value;
  value.type_ = Type::kObject;
  return value;
}

Value Value::MakeArray() {
  Value value;
  value.type_ = Type::kArray;
  return value;
}

bool Value::AsBool(bool fallback) const { return type_ == Type::kBool ? bool_ : fallback; }

double Value::AsNumber(double fallback) const { return type_ == Type::kNumber ? number_ : fallback; }

int64_t Value::AsInt(int64_t fallback) const {
  return type_ == Type::kNumber ? static_cast<int64_t>(number_) : fallback;
}

const std::string& Value::AsString() const { return text_; }

const Value* Value::Find(const std::string& key) const {
  if (type_ != Type::kObject) return nullptr;
  for (const auto& member : members_) {
    if (member.first == key) return &member.second;
  }
  return nullptr;
}

std::string Value::GetString(const std::string& key, const std::string& fallback) const {
  const Value* value = Find(key);
  return (value != nullptr && value->is_string()) ? value->text_ : fallback;
}

double Value::GetNumber(const std::string& key, double fallback) const {
  const Value* value = Find(key);
  return (value != nullptr && value->is_number()) ? value->number_ : fallback;
}

int64_t Value::GetInt(const std::string& key, int64_t fallback) const {
  const Value* value = Find(key);
  return (value != nullptr && value->is_number()) ? static_cast<int64_t>(value->number_) : fallback;
}

bool Value::GetBool(const std::string& key, bool fallback) const {
  const Value* value = Find(key);
  return (value != nullptr && value->is_bool()) ? value->bool_ : fallback;
}

void Value::Set(const std::string& key, Value value) {
  if (type_ != Type::kObject) {
    type_ = Type::kObject;
    items_.clear();
    members_.clear();
  }
  for (auto& member : members_) {
    if (member.first == key) {
      member.second = std::move(value);
      return;
    }
  }
  members_.emplace_back(key, std::move(value));
}

void Value::Push(Value value) {
  if (type_ != Type::kArray) {
    type_ = Type::kArray;
    members_.clear();
    items_.clear();
  }
  items_.push_back(std::move(value));
}

bool Value::Parse(const std::string& text, Value* out, std::string* error) {
  Parser parser(text);
  return parser.ParseDocument(out, error);
}

std::string Value::Dump() const {
  switch (type_) {
    case Type::kNull:
      return "null";
    case Type::kBool:
      return bool_ ? "true" : "false";
    case Type::kNumber: {
      char buffer[64] = {};
      if (std::floor(number_) == number_ && std::fabs(number_) < 1e15) {
        snprintf(buffer, sizeof(buffer), "%lld", static_cast<long long>(number_));
      } else {
        snprintf(buffer, sizeof(buffer), "%.10g", number_);
      }
      return std::string(buffer);
    }
    case Type::kString:
      return Quote(text_);
    case Type::kArray: {
      std::string out = "[";
      for (size_t i = 0; i < items_.size(); ++i) {
        if (i > 0) out += ",";
        out += items_[i].Dump();
      }
      out += "]";
      return out;
    }
    case Type::kObject: {
      std::string out = "{";
      for (size_t i = 0; i < members_.size(); ++i) {
        if (i > 0) out += ",";
        out += Quote(members_[i].first);
        out += ":";
        out += members_[i].second.Dump();
      }
      out += "}";
      return out;
    }
  }
  return "null";
}

std::string Quote(const std::string& text) {
  std::string out;
  out.reserve(text.size() + 2);
  out.push_back('"');
  for (const unsigned char c : text) {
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
          char buffer[8] = {};
          snprintf(buffer, sizeof(buffer), "\\u%04x", c);
          out += buffer;
        } else {
          out.push_back(static_cast<char>(c));
        }
        break;
    }
  }
  out.push_back('"');
  return out;
}

}  // namespace json
}  // namespace cg
