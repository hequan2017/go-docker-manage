// 左上角统计叠层：Direct2D + DirectWrite 直接画在交换链后备缓冲上。
// F1 由 App 控制显示/隐藏。数值全部来自 App 的统计快照，叠层本身不做采集。
#pragma once

#include <cstdint>
#include <string>

struct ID2D1Factory;
struct ID2D1RenderTarget;
struct ID2D1SolidColorBrush;
struct IDWriteFactory;
struct IDWriteTextFormat;
struct IDXGISurface;

namespace cg {

struct OverlayStats {
  std::string session;
  std::string connection;  // 连接状态（中文，直接展示）
  std::string transport;   // "WebRTC" / "UDP 回退"
  std::string resolution;  // "1920x1080@60"
  std::string decoder;     // "h264(d3d11va)"
  std::string audio;       // "opus 48kHz 立体声" / "关闭"

  double render_fps = 0.0;
  double recv_fps = 0.0;
  double bitrate_kbps = 0.0;
  double rtt_ms = 0.0;
  double jitter_ms = 0.0;
  double decode_ms = 0.0;
  double queue_ms = 0.0;
  double agent_capture_ms = 0.0;
  double agent_encode_ms = 0.0;

  uint64_t dropped_frames = 0;
  uint64_t lost_packets = 0;
  bool mouse_captured = false;
  bool webrtc = false;
};

class Overlay {
 public:
  Overlay();
  ~Overlay();

  Overlay(const Overlay&) = delete;
  Overlay& operator=(const Overlay&) = delete;

  bool Init(std::string* error);
  void Shutdown();

  // 交换链重建前必须调用，丢弃指向旧后备缓冲的 D2D 目标。
  void ResetTarget();

  bool visible() const { return visible_; }
  void Toggle() { visible_ = !visible_; }

  void Render(IDXGISurface* surface, int width, int height, const OverlayStats& stats);

 private:
  void EnsureTarget(IDXGISurface* surface);
  void CreateBrushes();

  bool visible_ = true;
  bool warned_target_failure_ = false;
  ID2D1Factory* factory_ = nullptr;
  IDWriteFactory* write_factory_ = nullptr;
  ID2D1RenderTarget* target_ = nullptr;
  IDXGISurface* target_surface_ = nullptr;
  ID2D1SolidColorBrush* text_brush_ = nullptr;
  ID2D1SolidColorBrush* dim_brush_ = nullptr;
  ID2D1SolidColorBrush* panel_brush_ = nullptr;
  ID2D1SolidColorBrush* accent_brush_ = nullptr;
  IDWriteTextFormat* title_format_ = nullptr;
  IDWriteTextFormat* body_format_ = nullptr;
};

}  // namespace cg
