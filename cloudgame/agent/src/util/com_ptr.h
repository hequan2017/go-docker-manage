// 极简 COM 智能指针：只保留项目需要的 AddRef/Release 语义，
// 不依赖 WRL（避免不同 SDK 版本差异），所有 COM 资源都走 RAII。
#pragma once

#include <utility>

namespace cg {

template <typename T>
class ComPtr {
 public:
  ComPtr() = default;
  ~ComPtr() { Reset(); }

  ComPtr(const ComPtr& other) : p_(other.p_) {
    if (p_) p_->AddRef();
  }

  ComPtr(ComPtr&& other) noexcept : p_(other.p_) { other.p_ = nullptr; }

  ComPtr& operator=(const ComPtr& other) {
    if (this != &other) {
      if (other.p_) other.p_->AddRef();
      Reset();
      p_ = other.p_;
    }
    return *this;
  }

  ComPtr& operator=(ComPtr&& other) noexcept {
    if (this != &other) {
      Reset();
      p_ = other.p_;
      other.p_ = nullptr;
    }
    return *this;
  }

  void Reset() {
    if (p_) {
      p_->Release();
      p_ = nullptr;
    }
  }

  T* Get() const { return p_; }
  T** Put() {
    Reset();
    return &p_;
  }
  void** PutVoid() {
    Reset();
    return reinterpret_cast<void**>(&p_);
  }
  T* operator->() const { return p_; }
  explicit operator bool() const { return p_ != nullptr; }
  bool operator!() const { return p_ == nullptr; }

 private:
  T* p_ = nullptr;
};

}  // namespace cg
