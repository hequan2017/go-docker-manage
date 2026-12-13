// 最小 JSON 解析/序列化实现（UTF-8），只覆盖控制面 API 需要的子集。
// 设计目标：无第三方依赖、错误信息可定位、对象保持插入顺序。
#pragma once

#include <cstdint>
#include <string>
#include <utility>
#include <vector>

namespace cg {
namespace json {

enum class Type { Null, Bool, Number, String, Array, Object };

class Value {
 public:
  Value() : type_(Type::Null) {}

  static Value MakeBool(bool v);
  static Value MakeNumber(double v);
  static Value MakeString(std::string v);
  static Value MakeArray();
  static Value MakeObject();

  Type type() const { return type_; }
  bool IsNull() const { return type_ == Type::Null; }
  bool IsBool() const { return type_ == Type::Bool; }
  bool IsNumber() const { return type_ == Type::Number; }
  bool IsString() const { return type_ == Type::String; }
  bool IsArray() const { return type_ == Type::Array; }
  bool IsObject() const { return type_ == Type::Object; }

  bool AsBool(bool def = false) const;
  double AsNumber(double def = 0.0) const;
  // 金额/毫秒等整数字段：四舍五入到 int64，避免浮点截断误差。
  int64_t AsInt64(int64_t def = 0) const;
  const std::string& AsString() const;

  const std::vector<Value>& items() const { return items_; }
  const std::vector<std::pair<std::string, Value>>& members() const { return members_; }

  // 对象字段查找；非对象或字段不存在返回 nullptr。
  const Value* Find(const std::string& key) const;
  Value* FindMutable(const std::string& key);

  // 带默认值的字段读取助手。
  std::string GetString(const std::string& key, const std::string& def = std::string()) const;
  int64_t GetInt64(const std::string& key, int64_t def = 0) const;
  double GetDouble(const std::string& key, double def = 0.0) const;
  bool GetBool(const std::string& key, bool def = false) const;

  // 构造助手：仅对 Object/Array 生效。
  void Set(const std::string& key, Value v);
  void Push(Value v);

 private:
  Type type_;
  bool bool_ = false;
  double number_ = 0.0;
  std::string string_;
  std::vector<Value> items_;
  std::vector<std::pair<std::string, Value>> members_;
};

// 解析整段文本；失败时 err 写入中文描述（含字节偏移），out 不被修改。
bool Parse(const std::string& text, Value& out, std::string& err);

// 紧凑序列化，用于写配置文件与调试日志。
std::string Stringify(const Value& v);

// 字符串转义（不含外层引号）。
std::string Escape(const std::string& s);

}  // namespace json
}  // namespace cg
