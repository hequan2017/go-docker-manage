#include "capture/cursor_compose.h"

#include <algorithm>

namespace cg {
namespace {

// 32bpp BGRA 的 alpha 混合（DIB 是非预乘 alpha）：out = src*a + dst*(1-a)。
// 用整数 + 127 再除 255 做四舍五入，避免浮点（采集线程每帧都要跑）。
inline uint8_t BlendChannel(uint8_t dst, uint8_t src, unsigned alpha) {
  const unsigned mixed = static_cast<unsigned>(src) * alpha + static_cast<unsigned>(dst) * (255u - alpha);
  return static_cast<uint8_t>((mixed + 127u) / 255u);
}

// 1bpp DIB 掩码：每字节最高位对应最左边的像素（与 GetFramePointerShape 的布局一致）。
inline bool MaskBit(const uint8_t* row, int x) {
  return ((row[x >> 3] >> (7 - (x & 7))) & 1) != 0;
}

// 单色掩码位展开成整字节：1 -> 0xFF，0 -> 0x00，供 (dst AND mask) XOR image 使用。
inline uint8_t MaskByte(bool bit) { return bit ? 0xFFu : 0x00u; }

}  // namespace

int ComposeCursorBgra(uint8_t* dst, int dst_width, int dst_height, int dst_stride, const uint8_t* shape,
                      size_t shape_size, const PointerShape& info, int dst_x, int dst_y) {
  if (!dst || !shape || dst_width <= 0 || dst_height <= 0) return 0;
  if (dst_stride < dst_width * 4) return 0;
  if (info.width <= 0 || info.height <= 0 || info.pitch <= 0) return 0;

  const int cursor_w = info.width;
  int cursor_h = info.height;
  const uint8_t* and_mask = nullptr;
  const uint8_t* xor_mask = nullptr;
  const uint8_t* color = nullptr;

  switch (info.kind) {
    case PointerShapeKind::kMonochrome: {
      // DXGI 文档：1bpp 的 AND 掩码后面紧跟同尺寸的 XOR 掩码，Height 是光标高度的两倍。
      if ((info.height % 2) != 0) return 0;
      cursor_h = info.height / 2;
      const size_t mask_pitch = static_cast<size_t>(info.pitch);
      if (mask_pitch * 8 < static_cast<size_t>(cursor_w)) return 0;
      if (shape_size < mask_pitch * static_cast<size_t>(info.height)) return 0;
      and_mask = shape;
      xor_mask = shape + mask_pitch * static_cast<size_t>(cursor_h);
      break;
    }
    case PointerShapeKind::kColor:
    case PointerShapeKind::kMaskedColor: {
      // 32bpp BGRA：每行 pitch 字节，宽 width 像素
      if (static_cast<size_t>(info.pitch) < static_cast<size_t>(cursor_w) * 4) return 0;
      if (shape_size < static_cast<size_t>(info.pitch) * static_cast<size_t>(cursor_h)) return 0;
      color = shape;
      break;
    }
    default:
      return 0;
  }

  // 越界裁剪：光标左上角可能在屏幕外（负坐标），也可能伸出右下边缘。
  // 用 long long 防止 dst_x 为 INT_MIN 时取负溢出。
  const long long clip_x0 = std::max<long long>(0, -static_cast<long long>(dst_x));
  const long long clip_y0 = std::max<long long>(0, -static_cast<long long>(dst_y));
  const long long clip_x1 =
      std::min<long long>(cursor_w, static_cast<long long>(dst_width) - static_cast<long long>(dst_x));
  const long long clip_y1 =
      std::min<long long>(cursor_h, static_cast<long long>(dst_height) - static_cast<long long>(dst_y));
  if (clip_x1 <= clip_x0 || clip_y1 <= clip_y0) return 0;

  const int x0 = static_cast<int>(clip_x0);
  const int x1 = static_cast<int>(clip_x1);
  const int y0 = static_cast<int>(clip_y0);
  const int y1 = static_cast<int>(clip_y1);

  const size_t dst_pitch = static_cast<size_t>(dst_stride);
  const size_t shape_pitch = static_cast<size_t>(info.pitch);

  for (int y = y0; y < y1; ++y) {
    // 目标行定位到裁剪后的第一个像素（dst_x + x0 一定在 [0, dst_width)）
    uint8_t* dst_row = dst + static_cast<size_t>(dst_y + y) * dst_pitch +
                       static_cast<size_t>(dst_x + x0) * 4;
    if (color) {
      const uint8_t* src_row = color + static_cast<size_t>(y) * shape_pitch;
      for (int x = x0; x < x1; ++x) {
        const uint8_t* src = src_row + static_cast<size_t>(x) * 4;
        uint8_t* pixel = dst_row + static_cast<size_t>(x - x0) * 4;
        if (info.kind == PointerShapeKind::kColor) {
          // COLOR：32bpp BGRA，直通 alpha 混合（B/G/R，保留桌面 alpha）
          const unsigned alpha = src[3];
          if (alpha == 0) continue;  // 全透明，跳过
          if (alpha == 255) {
            pixel[0] = src[0];
            pixel[1] = src[1];
            pixel[2] = src[2];
          } else {
            pixel[0] = BlendChannel(pixel[0], src[0], alpha);
            pixel[1] = BlendChannel(pixel[1], src[1], alpha);
            pixel[2] = BlendChannel(pixel[2], src[2], alpha);
          }
        } else {
          // MASKED_COLOR（DXGI 文档）：alpha 是只有 0x00/0xFF 的掩码，
          // 0x00 -> 用 RGB 直接替换屏幕像素；0xFF -> 屏幕像素与 RGB 异或。
          // 两者可统一写成 (dst AND mask) XOR rgb：mask=0x00 时 dst 被清零再异或 = rgb。
          // 文档只允许 0/0xFF，这里按 128 归一化，容错老驱动给的中间值。
          const uint8_t mask = (src[3] >= 128) ? 0xFFu : 0x00u;
          pixel[0] = static_cast<uint8_t>((pixel[0] & mask) ^ src[0]);
          pixel[1] = static_cast<uint8_t>((pixel[1] & mask) ^ src[1]);
          pixel[2] = static_cast<uint8_t>((pixel[2] & mask) ^ src[2]);
        }
      }
    } else {
      // MONOCHROME（DXGI 文档 / 经典 GDI 光标规则）：
      //   dst = (dst AND AND掩码) XOR XOR掩码
      // 四种组合分别是：保持不变 / 反色 / 黑 / 白。
      const uint8_t* and_row = and_mask + static_cast<size_t>(y) * shape_pitch;
      const uint8_t* xor_row = xor_mask + static_cast<size_t>(y) * shape_pitch;
      for (int x = x0; x < x1; ++x) {
        const uint8_t and_byte = MaskByte(MaskBit(and_row, x));
        const uint8_t xor_byte = MaskByte(MaskBit(xor_row, x));
        uint8_t* pixel = dst_row + static_cast<size_t>(x - x0) * 4;
        pixel[0] = static_cast<uint8_t>((pixel[0] & and_byte) ^ xor_byte);
        pixel[1] = static_cast<uint8_t>((pixel[1] & and_byte) ^ xor_byte);
        pixel[2] = static_cast<uint8_t>((pixel[2] & and_byte) ^ xor_byte);
      }
    }
  }

  // 覆盖到的目标像素数（与透明像素无关，便于调用方判断“光标是否真的落在画面里”）
  return (x1 - x0) * (y1 - y0);
}

}  // namespace cg
