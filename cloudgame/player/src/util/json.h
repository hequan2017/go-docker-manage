// 极简 JSON（够信令/统计用）：对象、数组、字符串、数字、布尔、null。
// 不依赖第三方库；解析失败返回带偏移的错误描述。
#pragma once

#include <cstdint>
#include <string>
#include <utility>
#include <vector>

namespace cg {
namespace json {

class Value {
 public:
  enum class Type { kNull, kBool, kNumber, kString, kArray, kObject };

  Value() = default;
  explicit Value(bool value) : type_(Type::kBool), bool_(value) {}
  explicit Value(double value) : type_(Type::kNumber), number_(value) {}
  explicit Value(int value) : type_(Type::kNumber), number_(static_cast<double>(value)) {}
  explicit Value(int64_t value) : type_(Type::kNumber), number_(static_cast<double>(value)) {}
  explicit Value(const char* value) : type_(Type::kString), text_(value ? value : "") {}
  explicit Value(std::string value) : type_(Type::kString), text_(std::move(value)) {}

  static Value MakeObject();
  static Value MakeArray();

  Type type() const { return type_; }
  bool is_null() const { return type_ == Type::kNull; }
  bool is_bool() const { return type_ == Type::kBool; }
  bool is_number() const { return type_ == Type::kNumber; }
  bool is_string() const { return type_ == Type::kString; }
  bool is_array() const { return type_ == Type::kArray; }
  bool is_object() const { return type_ == Type::kObject; }

  bool AsBool(bool fallback = false) const;
  double AsNumber(double fallback = 0.0) const;
  int64_t AsInt(int64_t fallback = 0) const;
  const std::string& AsString() const;

  // 对象成员访问：不存在返回 nullptr。
  const Value* Find(const std::string& key) const;
  std::string GetString(const std::string& key, const std::string& fallback = std::string()) const;
  double GetNumber(const std::string& key, double fallback = 0.0) const;
  int64_t GetInt(const std::string& key, int64_t fallback = 0) const;
  bool GetBool(const std::string& key, bool fallback = false) const;

  const std::vector<Value>& items() const { return items_; }
  const std::vector<std::pair<std::string, Value>>& members() const { return members_; }

  void Set(const std::string& key, Value value);
  void Push(Value value);

  static bool Parse(const std::string& text, Value* out, std::string* error);
  std::string Dump() const;

 private:
  Type type_ = Type::kNull;
  bool bool_ = false;
  double number_ = 0.0;
  std::string text_;
  std::vector<Value> items_;
  std::vector<std::pair<std::string, Value>> members_;
};

// 转义为带引号的 JSON 字符串字面量，用于手工拼消息。
std::string Quote(const std::string& text);

}  // namespace json
}  // namespace cg
