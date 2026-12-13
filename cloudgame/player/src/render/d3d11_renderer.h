// D3D11 视频渲染：DXGI flip-model 交换链 + 全屏三角形 + NV12→RGB(BT.709 limited)。
//
// 说明：
//   - 交换链 BufferCount=2；支持 tearing 时 Present(0, ALLOW_TEARING)，
//     否则 sync interval 0（不等待垂直同步），优先降低端到端延迟；
//   - NV12 用两张纹理承载：Y 平面 R8，UV 平面 R8G8。相比单张 DXGI_FORMAT_NV12
//     纹理，Map 的行距/平面偏移语义在各家驱动上更明确；
//   - 窗口 resize 时重建后备缓冲（由 App 在 WM_SIZE 后调用 Resize）；
//   - D3D11 设备丢失（DXGI_ERROR_DEVICE_REMOVED/RESET/HUNG）不再在 Present 里空转：
//     只标记 device_lost_，由 App 调用 RecoverFromDeviceLost 重建设备/交换链，重建失败则退出。
#pragma once

#include <windows.h>

#include <cstdint>
#include <string>

struct ID3D11Device;
struct ID3D11DeviceContext;
struct ID3D11RenderTargetView;
struct ID3D11ShaderResourceView;
struct ID3D11Texture2D;
struct ID3D11VertexShader;
struct ID3D11PixelShader;
struct ID3D11SamplerState;
struct IDXGISurface;
struct IDXGISwapChain1;

namespace cg {

class D3D11Renderer {
 public:
  D3D11Renderer();
  ~D3D11Renderer();

  D3D11Renderer(const D3D11Renderer&) = delete;
  D3D11Renderer& operator=(const D3D11Renderer&) = delete;

  bool Init(HWND hwnd, int width, int height, std::string* error);
  void Shutdown();

  bool Resize(int width, int height, std::string* error);

  // 上传一帧 NV12 并绘制；nv12 为空时只清屏。
  bool DrawVideo(const uint8_t* nv12, int width, int height, std::string* error);
  void ClearBlack();
  bool Present();

  // 设备丢失后重建 ID3D11Device + 交换链 + 管线；连续失败超过上限后返回 false（由 App 退出）。
  bool RecoverFromDeviceLost(std::string* error);

  bool device_lost() const { return device_lost_; }
  bool tearing_supported() const { return tearing_supported_; }
  ID3D11Device* device() const { return device_; }
  ID3D11DeviceContext* context() const { return context_; }
  IDXGISurface* backbuffer_surface() const { return backbuffer_surface_; }
  int width() const { return width_; }
  int height() const { return height_; }
  const std::string& adapter_name() const { return adapter_name_; }

 private:
  bool CreateDevice(std::string* error);
  bool CreateSwapChain(std::string* error);
  bool CreateBackbufferViews(std::string* error);
  bool CreatePipeline(std::string* error);
  bool CreateVideoTextures(int width, int height, std::string* error);
  void ReleaseBackbufferViews();
  void ReleaseVideoTextures();
  // 释放所有与设备相关的 COM 对象（保留 hwnd_/尺寸），供设备重建与 Shutdown 复用。
  void ReleaseDeviceResources();
  // 只重建交换链与后备缓冲视图（设备仍可用时的 ResizeBuffers 降级路径）。
  bool RebuildSwapChain(int width, int height, std::string* error);
  void MarkDeviceLost(long hr, const char* reason);

  HWND hwnd_ = nullptr;
  int width_ = 0;
  int height_ = 0;
  bool tearing_supported_ = false;
  bool device_lost_ = false;
  int recovery_attempts_ = 0;    // 连续重建次数：成功清零，超过上限交给 App 退出
  int present_failures_ = 0;     // 连续 Present 失败次数（非设备丢失错误）
  uint64_t last_present_log_ms_ = 0;
  std::string adapter_name_;

  ID3D11Device* device_ = nullptr;
  ID3D11DeviceContext* context_ = nullptr;
  IDXGISwapChain1* swapchain_ = nullptr;
  ID3D11RenderTargetView* render_target_ = nullptr;
  IDXGISurface* backbuffer_surface_ = nullptr;

  ID3D11VertexShader* vertex_shader_ = nullptr;
  ID3D11PixelShader* pixel_shader_ = nullptr;
  ID3D11SamplerState* sampler_ = nullptr;

  ID3D11Texture2D* texture_y_ = nullptr;
  ID3D11ShaderResourceView* srv_y_ = nullptr;
  ID3D11Texture2D* texture_uv_ = nullptr;
  ID3D11ShaderResourceView* srv_uv_ = nullptr;
  int video_width_ = 0;
  int video_height_ = 0;
};

}  // namespace cg
