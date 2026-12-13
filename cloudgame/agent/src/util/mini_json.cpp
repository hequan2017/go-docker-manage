#include "util/mini_json.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <limits>

namespace cg {
namespace json {
namespace {

constexpr int kMaxDepth = 64;

void AppendEscaped(std::string* out, const std::string& s) {
  out->push_back('"');
  for (size_t i = 0; i < s.size(); ++i) {
    const unsigned char c = static_cast<unsigned char>(s[i]);
    switch (c) {
      case '"': out->append("\\\""); break;
      case '\\': out->append("\\\\"); break;
      case '\b': out->append("\\b"); break;
      case '\f': out->append("\\f"); break;
      case '\n': out->append("\\n"); break;
      case '\r': out->append("\\r"); break;
      case '\t': out->append("\\t"); break;
      default:
        if (c < 0x20) {
          char buf[8];
          std::snprintf(buf, sizeof(buf), "\\u%04x", static_cast<unsigned>(c));
          out->append(buf);
        } else {
          out->push_back(static_cast<char>(c));
        }
        break;
    }
  }
  out->push_back('"');
}

void AppendNumber(std::string* out, double v) {
  if (!std::isfinite(v)) {
    out->append("0");
    return;
  }
  // 整数值直接输出整数，便于阅读（fps 之类的小数用 %g 保留有效位）
  if (v == std::floor(v) && std::fabs(v) < 1e15) {
    char buf[32];
    std::snprintf(buf, sizeof(buf), "%lld", static_cast<long long>(v));
    out->append(buf);
    return;
  }
  char buf[64];
  std::snprintf(buf, sizeof(buf), "%.10g", v);
  out->append(buf);
}

void DumpValue(const Value& v, std::string* out) {
  switch (v.type()) {
    case Value::Type::kNull: out->append("null"); break;
    case Value::Type::kBool: out->append(v.AsBool() ? "true" : "false"); break;
    case Value::Type::kNumber: AppendNumber(out, v.AsDouble()); break;
    case Value::Type::kString: AppendEscaped(out, v.AsString()); break;
    case Value::Type::kArray: {
      out->push_back('[');
      const auto& items = v.items();
      for (size_t i = 0; i < items.size(); ++i) {
        if (i) out->push_back(',');
        DumpValue(items[i], out);
      }
      out->push_back(']');
      break;
    }
    case Value::Type::kObject: {
      out->push_back('{');
      const auto& members = v.members();
      for (size_t i = 0; i < members.size(); ++i) {
        if (i) out->push_back(',');
        AppendEscaped(out, members[i].first);
        out->push_back(':');
        DumpValue(members[i].second, out);
      }
      out->push_back('}');
      break;
    }
  }
}

class Parser {
 public:
  Parser(const std::string& text, std::string* err) : s_(text), err_(err) {}

  bool Run(Value* out) {
    SkipSpace();
    if (!ParseValue(out, 0)) return false;
    SkipSpace();
    if (pos_ != s_.size()) {
      Fail("JSON 末尾存在多余字符");
      return false;
    }
    return true;
  }

 private:
  void Fail(const char* msg) {
    if (err_) {
      char buf[64];
      std::snprintf(buf, sizeof(buf), "（偏移 %zu）", pos_);
      *err_ = std::string(msg) + buf;
    }
  }

  void SkipSpace() {
    while (pos_ < s_.size()) {
      const char c = s_[pos_];
      if (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
        ++pos_;
      } else {
        break;
      }
    }
  }

  bool ParseValue(Value* out, int depth) {
    if (depth > kMaxDepth) {
      Fail("JSON 嵌套过深");
      return false;
    }
    if (pos_ >= s_.size()) {
      Fail("JSON 提前结束");
      return false;
    }
    const char c = s_[pos_];
    switch (c) {
      case '{': return ParseObject(out, depth);
      case '[': return ParseArray(out, depth);
      case '"': {
        std::string v;
        if (!ParseString(&v)) return false;
        *out = Value(std::move(v));
        return true;
      }
      case 't':
        if (s_.compare(pos_, 4, "true") == 0) {
          pos_ += 4;
          *out = Value(true);
          return true;
        }
        Fail("非法字面量，期望 true");
        return false;
      case 'f':
        if (s_.compare(pos_, 5, "false") == 0) {
          pos_ += 5;
          *out = Value(false);
          return true;
        }
        Fail("非法字面量，期望 false");
        return false;
      case 'n':
        if (s_.compare(pos_, 4, "null") == 0) {
          pos_ += 4;
          *out = Value();
          return true;
        }
        Fail("非法字面量，期望 null");
        return false;
      default: return ParseNumber(out);
    }
  }

  bool ParseNumber(Value* out) {
    const char* start = s_.c_str() + pos_;
    char* end = nullptr;
    const double v = std::strtod(start, &end);
    if (end == start) {
      Fail("非法数字");
      return false;
    }
    pos_ += static_cast<size_t>(end - start);
    *out = Value(v);
    return true;
  }

  bool ParseHex4(unsigned* out) {
    if (pos_ + 4 > s_.size()) {
      Fail("\\u 转义长度不足");
      return false;
    }
    unsigned v = 0;
    for (int i = 0; i < 4; ++i) {
      const char c = s_[pos_ + static_cast<size_t>(i)];
      v <<= 4;
      if (c >= '0' && c <= '9') {
        v |= static_cast<unsigned>(c - '0');
      } else if (c >= 'a' && c <= 'f') {
        v |= static_cast<unsigned>(c - 'a' + 10);
      } else if (c >= 'A' && c <= 'F') {
        v |= static_cast<unsigned>(c - 'A' + 10);
      } else {
        Fail("\\u 转义含非法十六进制字符");
        return false;
      }
    }
    pos_ += 4;
    *out = v;
    return true;
  }

  static void AppendUtf8(std::string* out, unsigned cp) {
    if (cp < 0x80) {
      out->push_back(static_cast<char>(cp));
    } else if (cp < 0x800) {
      out->push_back(static_cast<char>(0xC0 | (cp >> 6)));
      out->push_back(static_cast<char>(0x80 | (cp & 0x3F)));
    } else if (cp < 0x10000) {
      out->push_back(static_cast<char>(0xE0 | (cp >> 12)));
      out->push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
      out->push_back(static_cast<char>(0x80 | (cp & 0x3F)));
    } else {
      out->push_back(static_cast<char>(0xF0 | (cp >> 18)));
      out->push_back(static_cast<char>(0x80 | ((cp >> 12) & 0x3F)));
      out->push_back(static_cast<char>(0x80 | ((cp >> 6) & 0x3F)));
      out->push_back(static_cast<char>(0x80 | (cp & 0x3F)));
    }
  }

  bool ParseString(std::string* out) {
    if (pos_ >= s_.size() || s_[pos_] != '"') {
      Fail("期望字符串");
      return false;
    }
    ++pos_;
    out->clear();
    while (pos_ < s_.size()) {
      const char c = s_[pos_++];
      if (c == '"') return true;
      if (c != '\\') {
        out->push_back(c);
        continue;
      }
      if (pos_ >= s_.size()) {
        Fail("字符串转义不完整");
        return false;
      }
      const char e = s_[pos_++];
      switch (e) {
        case '"': out->push_back('"'); break;
        case '\\': out->push_back('\\'); break;
        case '/': out->push_back('/'); break;
        case 'b': out->push_back('\b'); break;
        case 'f': out->push_back('\f'); break;
        case 'n': out->push_back('\n'); break;
        case 'r': out->push_back('\r'); break;
        case 't': out->push_back('\t'); break;
        case 'u': {
          unsigned cp = 0;
          if (!ParseHex4(&cp)) return false;
          // 代理对：高代理 + 低代理合成一个码点
          if (cp >= 0xD800 && cp <= 0xDBFF && pos_ + 6 <= s_.size() && s_[pos_] == '\\' && s_[pos_ + 1] == 'u') {
            const size_t save = pos_;
            pos_ += 2;
            unsigned low = 0;
            if (ParseHex4(&low) && low >= 0xDC00 && low <= 0xDFFF) {
              cp = 0x10000 + ((cp - 0xD800) << 10) + (low - 0xDC00);
            } else {
              pos_ = save;
            }
          }
          AppendUtf8(out, cp);
          break;
        }
        default:
          Fail("未知的字符串转义");
          return false;
      }
    }
    Fail("字符串未闭合");
    return false;
  }

  bool ParseArray(Value* out, int depth) {
    ++pos_;  // '['
    Value arr;  // 空数组按需在 Push 时转为 kArray
    SkipSpace();
    if (pos_ < s_.size() && s_[pos_] == ']') {
      ++pos_;
      *out = std::move(arr);
      return true;
    }
    for (;;) {
      SkipSpace();
      Value item;
      if (!ParseValue(&item, depth + 1)) return false;
      arr.Push(std::move(item));
      SkipSpace();
      if (pos_ >= s_.size()) {
        Fail("数组未闭合");
        return false;
      }
      if (s_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (s_[pos_] == ']') {
        ++pos_;
        *out = std::move(arr);
        return true;
      }
      Fail("数组元素之间期望 ',' 或 ']'");
      return false;
    }
  }

  bool ParseObject(Value* out, int depth) {
    ++pos_;  // '{'
    Value obj;
    SkipSpace();
    if (pos_ < s_.size() && s_[pos_] == '}') {
      ++pos_;
      *out = std::move(obj);
      return true;
    }
    for (;;) {
      SkipSpace();
      std::string key;
      if (!ParseString(&key)) return false;
      SkipSpace();
      if (pos_ >= s_.size() || s_[pos_] != ':') {
        Fail("对象字段后期望 ':'");
        return false;
      }
      ++pos_;
      SkipSpace();
      Value member;
      if (!ParseValue(&member, depth + 1)) return false;
      obj.Set(key, std::move(member));
      SkipSpace();
      if (pos_ >= s_.size()) {
        Fail("对象未闭合");
        return false;
      }
      if (s_[pos_] == ',') {
        ++pos_;
        continue;
      }
      if (s_[pos_] == '}') {
        ++pos_;
        *out = std::move(obj);
        return true;
      }
      Fail("对象字段之间期望 ',' 或 '}'");
      return false;
    }
  }

  const std::string& s_;
  std::string* err_;
  size_t pos_ = 0;
};

}  // namespace

Value::Value() = default;
Value::Value(bool v) : type_(Type::kBool), bool_(v) {}
Value::Value(int v) : type_(Type::kNumber), num_(static_cast<double>(v)) {}
Value::Value(int64_t v) : type_(Type::kNumber), num_(static_cast<double>(v)) {}
Value::Value(double v) : type_(Type::kNumber), num_(v) {}
Value::Value(const char* v) : type_(Type::kString), str_(v ? v : "") {}
Value::Value(std::string v) : type_(Type::kString), str_(std::move(v)) {}

bool Value::AsBool(bool def) const { return type_ == Type::kBool ? bool_ : def; }
double Value::AsDouble(double def) const { return type_ == Type::kNumber ? num_ : def; }
int64_t Value::AsInt(int64_t def) const {
  return type_ == Type::kNumber ? static_cast<int64_t>(num_) : def;
}

const std::string& Value::AsString() const {
  static const std::string kEmpty;
  return type_ == Type::kString ? str_ : kEmpty;
}

bool Value::Has(const std::string& key) const { return Find(key) != nullptr; }

const Value* Value::Find(const std::string& key) const {
  if (type_ != Type::kObject) return nullptr;
  for (const auto& m : obj_) {
    if (m.first == key) return &m.second;
  }
  return nullptr;
}

void Value::Set(const std::string& key, Value v) {
  if (type_ != Type::kObject) {
    type_ = Type::kObject;
    arr_.clear();
    str_.clear();
  }
  for (auto& m : obj_) {
    if (m.first == key) {
      m.second = std::move(v);
      return;
    }
  }
  obj_.emplace_back(key, std::move(v));
}

void Value::Push(Value v) {
  if (type_ != Type::kArray) {
    type_ = Type::kArray;
    obj_.clear();
    str_.clear();
  }
  arr_.push_back(std::move(v));
}

std::string Value::GetString(const std::string& key, const std::string& def) const {
  const Value* v = Find(key);
  return (v && v->IsString()) ? v->str_ : def;
}

int64_t Value::GetInt(const std::string& key, int64_t def) const {
  const Value* v = Find(key);
  return (v && v->IsNumber()) ? v->AsInt() : def;
}

double Value::GetDouble(const std::string& key, double def) const {
  const Value* v = Find(key);
  return (v && v->IsNumber()) ? v->num_ : def;
}

bool Value::GetBool(const std::string& key, bool def) const {
  const Value* v = Find(key);
  return (v && v->IsBool()) ? v->bool_ : def;
}

std::string Value::Dump() const {
  std::string out;
  DumpValue(*this, &out);
  return out;
}

bool Value::Parse(const std::string& text, Value* out, std::string* err) {
  if (!out) return false;
  Parser p(text, err);
  return p.Run(out);
}

void Writer::BeginValue() {
  if (!ok_ || stack_.empty()) return;
  Frame& f = stack_.back();
  if (f.is_object) {
    if (f.expect_key) {
      ok_ = false;
      return;
    }
    f.expect_key = true;
  } else {
    if (!f.first) out_.push_back(',');
    f.first = false;
  }
}

Writer& Writer::BeginObject() {
  BeginValue();
  if (!ok_) return *this;
  out_.push_back('{');
  stack_.push_back(Frame{true, true, true});
  return *this;
}

Writer& Writer::EndObject() {
  if (!ok_) return *this;
  if (stack_.empty() || !stack_.back().is_object) {
    ok_ = false;
    return *this;
  }
  if (!stack_.back().expect_key) {
    ok_ = false;
    return *this;
  }
  out_.push_back('}');
  stack_.pop_back();
  return *this;
}

Writer& Writer::BeginArray() {
  BeginValue();
  if (!ok_) return *this;
  out_.push_back('[');
  stack_.push_back(Frame{false, true, false});
  return *this;
}

Writer& Writer::EndArray() {
  if (!ok_) return *this;
  if (stack_.empty() || stack_.back().is_object) {
    ok_ = false;
    return *this;
  }
  out_.push_back(']');
  stack_.pop_back();
  return *this;
}

Writer& Writer::Key(const std::string& key) {
  if (!ok_) return *this;
  if (stack_.empty() || !stack_.back().is_object || !stack_.back().expect_key) {
    ok_ = false;
    return *this;
  }
  Frame& f = stack_.back();
  if (!f.first) out_.push_back(',');
  f.first = false;
  f.expect_key = false;
  AppendEscaped(&out_, key);
  out_.push_back(':');
  return *this;
}

Writer& Writer::Str(const std::string& v) {
  BeginValue();
  if (!ok_) return *this;
  AppendEscaped(&out_, v);
  return *this;
}

Writer& Writer::Int(int64_t v) {
  BeginValue();
  if (!ok_) return *this;
  char buf[32];
  std::snprintf(buf, sizeof(buf), "%lld", static_cast<long long>(v));
  out_.append(buf);
  return *this;
}

Writer& Writer::Num(double v) {
  BeginValue();
  if (!ok_) return *this;
  AppendNumber(&out_, v);
  return *this;
}

Writer& Writer::Bool(bool v) {
  BeginValue();
  if (!ok_) return *this;
  out_.append(v ? "true" : "false");
  return *this;
}

Writer& Writer::Null() {
  BeginValue();
  if (!ok_) return *this;
  out_.append("null");
  return *this;
}

}  // namespace json
}  // namespace cg