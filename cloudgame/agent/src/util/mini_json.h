// 极简 JSON：解析信令消息 + 有序序列化。只覆盖云游戏协议用到的子集，
// 不引入 nlohmann 等第三方库（见 README 的依赖约束）。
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
  using Member = std::pair<std::string, Value>;
  using Members = std::vector<Member>;
  using Items = std::vector<Value>;

  Value();
  Value(bool v);
  Value(int v);
  Value(int64_t v);
  Value(double v);
  Value(const char* v);
  Value(std::string v);

  Type type() const { return type_; }
  bool IsNull() const { return type_ == Type::kNull; }
  bool IsBool() const { return type_ == Type::kBool; }
  bool IsNumber() const { return type_ == Type::kNumber; }
  bool IsString() const { return type_ == Type::kString; }
  bool IsArray() const { return type_ == Type::kArray; }
  bool IsObject() const { return type_ == Type::kObject; }

  bool AsBool(bool def = false) const;
  double AsDouble(double def = 0.0) const;
  int64_t AsInt(int64_t def = 0) const;
  const std::string& AsString() const;

  const Items& items() const { return arr_; }
  const Members& members() const { return obj_; }

  bool Has(const std::string& key) const;
  const Value* Find(const std::string& key) const;
  void Set(const std::string& key, Value v);
  void Push(Value v);

  // 字段缺失或类型不符时返回默认值
  std::string GetString(const std::string& key, const std::string& def = std::string()) const;
  int64_t GetInt(const std::string& key, int64_t def = 0) const;
  double GetDouble(const std::string& key, double def = 0.0) const;
  bool GetBool(const std::string& key, bool def = false) const;

  std::string Dump() const;
  static bool Parse(const std::string& text, Value* out, std::string* err);

 private:
  Type type_ = Type::kNull;
  bool bool_ = false;
  double num_ = 0.0;
  std::string str_;
  Items arr_;
  Members obj_;
};

// 有序 JSON 构建器；调用序列写错时 ok() 变 false（由调用方记录日志）。
class Writer {
 public:
  Writer& BeginObject();
  Writer& EndObject();
  Writer& BeginArray();
  Writer& EndArray();
  Writer& Key(const std::string& key);
  Writer& Str(const std::string& v);
  Writer& Int(int64_t v);
  Writer& Num(double v);
  Writer& Bool(bool v);
  Writer& Null();

  bool ok() const { return ok_; }
  const std::string& str() const { return out_; }
  std::string Take() { return out_; }

 private:
  struct Frame {
    bool is_object = false;
    bool first = true;
    bool expect_key = true;
  };
  void BeginValue();
  std::string out_;
  std::vector<Frame> stack_;
  bool ok_ = true;
};

}  // namespace json
}  // namespace cg
