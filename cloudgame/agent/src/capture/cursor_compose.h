// 桌面复制光标合成（纯 CPU，不依赖 Win32/DXGI，便于在 macOS 上用合成数据测试）。
//
// Desktop Duplication 的桌面纹理本身不含硬件光标：桌面、启动器、资源管理器这类
// 不自己画光标的场景，串流画面里就看不到鼠标。DXGI 通过
// DXGI_OUTDUPL_FRAME_INFO.PointerPosition / PointerShape 单独下发光标形状与位置，
// 本模块按 DXGI 文档的规则把它合成进 32bpp BGRA 桌面图（CPU 路径在 staging 回读之后、
// swscale 转 NV12 之前）。游戏自绘光标（软件光标）本来就被游戏画进了桌面纹理，
// 不经过这里，也不受影响。
#pragma once

#include <cstddef>
#include <cstdint>

namespace cg {

// 数值与 DXGI_OUTDUPL_POINTER_SHAPE_TYPE 一一对应（0x1/0x2/0x4）。
// 这里刻意不 include dxgi1_2.h，保证本模块能脱离 Windows SDK 单独编译/测试；
// dxgi_capture.cpp 用 static_cast 转换，两边靠注释与下面的 static_assert 对齐。
enum class PointerShapeKind : uint32_t {
  kMonochrome = 0x1,
  kColor = 0x2,
  kMaskedColor = 0x4,
};

// DXGI_OUTDUPL_POINTER_SHAPE_INFO 的子集（HotSpot 只保留下来便于排查，绘制不用它，
// 与 DXGI 文档一致：光标按左上角定位，不是按热点定位）。
// Monochrome：height 是 AND 掩码 + XOR 掩码两块拼起来的总行数（= 光标高度 * 2），
//             pitch 是 1bpp 每行的字节数；
// Color / MaskedColor：height 是光标高度，pitch 是每行字节数（≥ width * 4）。
struct PointerShape {
  PointerShapeKind kind = PointerShapeKind::kColor;
  int width = 0;
  int height = 0;
  int pitch = 0;
  int hotspot_x = 0;
  int hotspot_y = 0;
};

// 把光标形状合成进 32bpp BGRA 图像（每像素 B,G,R,A）。
//   dst/dst_width/dst_height/dst_stride：目标图起始地址、宽高、行字节数（stride ≥ width*4）
//   shape/shape_size：DXGI 下发的光标形状缓冲及其有效字节数
//   info：形状信息（宽高/pitch/类型）
//   dst_x/dst_y：光标左上角在目标图中的坐标，可跨出左上（负值）或右下边缘，内部会裁剪
// 返回光标矩形覆盖到的目标像素数（已按边界裁剪；0 表示形状非法或完全在目标图外）。
// 目标图与形状缓冲不能重叠；函数不加锁、不分配内存，可在采集线程里逐帧调用。
int ComposeCursorBgra(uint8_t* dst, int dst_width, int dst_height, int dst_stride, const uint8_t* shape,
                      size_t shape_size, const PointerShape& info, int dst_x, int dst_y);

}  // namespace cg
