# cg-player：云游戏播放端（Windows 原生 C++17）
#
# 传输默认走 libwebrtc（PeerConnection 收流 + DataChannel 发输入），
# 找不到 libwebrtc 或显式 -DCG_TRANSPORT=udp 时回退到裸 UDP 分片收流（bring-up only）。
#
# 依赖：
#   - Windows SDK（D3D11 / DXGI / Direct2D / DirectWrite / WASAPI / Winsock2 / WinHTTP / Raw Input）
#   - FFmpeg（libavcodec / libavutil / libswscale，用于 H.264 解码，优先 d3d11va）
#   - libopus（UDP 回退路径的音频解码）
#   - libwebrtc（M120/M125，可选；CG_WEBRTC_ROOT 指定）
cmake_minimum_required(VERSION 3.24)
project(cg-player LANGUAGES CXX)

if (NOT WIN32)
  message(FATAL_ERROR "cg-player 只能在 Windows 上构建：依赖 D3D11 / DXGI / Direct2D / WASAPI")
endif()

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (NOT CMAKE_BUILD_TYPE AND NOT CMAKE_CONFIGURATION_TYPES)
  set(CMAKE_BUILD_TYPE Release CACHE STRING "构建类型" FORCE)
endif()

# ---- 传输开关 ----
set(CG_TRANSPORT "webrtc" CACHE STRING "媒体传输：webrtc（默认，libwebrtc）或 udp（裸 UDP 回退）")
set_property(CACHE CG_TRANSPORT PROPERTY STRINGS webrtc udp)
option(CG_ENABLE_WEBRTC "启用 libwebrtc 收流（默认 ON；找不到库时自动降级）" ON)
option(CG_WEBRTC_USE_NV12 "libwebrtc 解码帧使用 kNV12 帧缓冲（M120+；老版本可关掉走 I420）" ON)
option(CG_ZERO_COPY "预留：D3D11 纹理直送编码器（当前未实现）" OFF)
option(CG_MSVC_STATIC_RUNTIME "使用 /MT 静态 CRT（必须与 libwebrtc 的 CRT 一致）" OFF)
set(CG_WEBRTC_ROOT "" CACHE PATH "libwebrtc 安装前缀（包含 include/ 与 webrtc.lib）")

if (CG_MSVC_STATIC_RUNTIME)
  set(CMAKE_MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>")
endif()

if (CG_TRANSPORT STREQUAL "udp")
  set(CG_ENABLE_WEBRTC OFF)
  message(STATUS "cg-player: CG_TRANSPORT=udp，使用裸 UDP 回退，不编译 libwebrtc")
endif()

add_executable(cg-player
  src/main.cpp
  src/app.cpp
  src/config.cpp
  src/net/heartbeat.cpp
  src/net/net_init.cpp
  src/net/net_util.cpp
  src/net/ws_client.cpp
  src/net/udp_receiver.cpp
  src/decode/h264_decoder.cpp
  src/render/d3d11_renderer.cpp
  src/ui/overlay.cpp
  src/input/raw_input.cpp
  src/audio/audio_player.cpp
  src/util/log.cpp
  src/util/json.cpp
)

target_include_directories(cg-player PRIVATE
  "${CMAKE_CURRENT_SOURCE_DIR}/src"
  "${CMAKE_CURRENT_SOURCE_DIR}/../protocol"   # wire.h：与 agent 共用的线格式
)

target_compile_definitions(cg-player PRIVATE
  WIN32_LEAN_AND_MEAN
  NOMINMAX
  UNICODE
  _UNICODE
  _CRT_SECURE_NO_WARNINGS
  _WIN32_WINNT=0x0A00
)

if (MSVC)
  target_compile_options(cg-player PRIVATE /W4 /permissive- /utf-8 /EHsc)
endif()

# ---- FFmpeg（H.264 解码） ----
# vcpkg 安装后头文件在 <installed>/include、库在 <installed>/lib；
# 也允许用 -DFFMPEG_ROOT=<前缀> 手工指定。
set(_cg_ffmpeg_hints
  "${FFMPEG_ROOT}"
  "$ENV{FFMPEG_ROOT}"
  "${VCPKG_INSTALLED_DIR}/${VCPKG_TARGET_TRIPLET}"
)
find_path(FFMPEG_INCLUDE_DIR NAMES libavcodec/avcodec.h HINTS ${_cg_ffmpeg_hints} PATH_SUFFIXES include)
find_library(AVCODEC_LIBRARY NAMES avcodec HINTS ${_cg_ffmpeg_hints} PATH_SUFFIXES lib bin)
find_library(AVUTIL_LIBRARY NAMES avutil HINTS ${_cg_ffmpeg_hints} PATH_SUFFIXES lib bin)
find_library(SWSCALE_LIBRARY NAMES swscale HINTS ${_cg_ffmpeg_hints} PATH_SUFFIXES lib bin)

if (NOT FFMPEG_INCLUDE_DIR OR NOT AVCODEC_LIBRARY OR NOT AVUTIL_LIBRARY OR NOT SWSCALE_LIBRARY)
  message(FATAL_ERROR
    "未找到 FFmpeg（libavcodec/libavutil/libswscale）。\n"
    "请先执行：vcpkg install ffmpeg:x64-windows\n"
    "或用 -DFFMPEG_ROOT=<FFmpeg 前缀目录> 指定。")
endif()

# ---- libopus（UDP 回退路径音频） ----
set(_cg_opus_hints
  "${OPUS_ROOT}"
  "$ENV{OPUS_ROOT}"
  "${VCPKG_INSTALLED_DIR}/${VCPKG_TARGET_TRIPLET}"
)
find_path(OPUS_INCLUDE_DIR NAMES opus/opus.h HINTS ${_cg_opus_hints} PATH_SUFFIXES include)
find_library(OPUS_LIBRARY NAMES opus HINTS ${_cg_opus_hints} PATH_SUFFIXES lib bin)

if (NOT OPUS_INCLUDE_DIR OR NOT OPUS_LIBRARY)
  message(FATAL_ERROR
    "未找到 libopus。\n"
    "请先执行：vcpkg install opus:x64-windows\n"
    "或用 -DOPUS_ROOT=<Opus 前缀目录> 指定。")
endif()

target_include_directories(cg-player PRIVATE "${FFMPEG_INCLUDE_DIR}" "${OPUS_INCLUDE_DIR}")

# ---- libwebrtc（可选，默认尝试启用） ----
if (CG_ENABLE_WEBRTC)
  find_path(WEBRTC_INCLUDE_DIR
    NAMES api/peer_connection_interface.h
    HINTS "${CG_WEBRTC_ROOT}" "$ENV{CG_WEBRTC_ROOT}"
    PATH_SUFFIXES include)
  find_library(WEBRTC_LIBRARY
    NAMES webrtc
    HINTS "${CG_WEBRTC_ROOT}" "$ENV{CG_WEBRTC_ROOT}"
    PATH_SUFFIXES lib obj)

  if (WEBRTC_INCLUDE_DIR AND WEBRTC_LIBRARY)
    message(STATUS "cg-player: libwebrtc = ${WEBRTC_LIBRARY}")
    target_sources(cg-player PRIVATE src/transport/webrtc_receiver.cpp)
    target_compile_definitions(cg-player PRIVATE CG_ENABLE_WEBRTC=1)
    if (CG_WEBRTC_USE_NV12)
      target_compile_definitions(cg-player PRIVATE CG_WEBRTC_USE_NV12=1)
    endif()
    target_include_directories(cg-player PRIVATE "${WEBRTC_INCLUDE_DIR}")
    target_link_libraries(cg-player PRIVATE
      "${WEBRTC_LIBRARY}"
      # libwebrtc 在 Windows 上依赖的系统库（与 agent 侧保持一致；静态链接时需要）
      secur32 crypt32 iphlpapi shlwapi userenv version
      dmoguids wmcodecdspuuid msdmo strmiids amstrmid avrt
      oleaut32 uuid mfplat mfuuid mfreadwrite
    )
  else()
    message(WARNING
      "未找到 libwebrtc（CG_WEBRTC_ROOT=${CG_WEBRTC_ROOT}），自动降级为裸 UDP 回退。\n"
      "如需 WebRTC：-DCG_WEBRTC_ROOT=<前缀>（包含 include/api/... 与 lib/webrtc.lib），\n"
      "或用 -DCG_TRANSPORT=udp 明确选择回退。")
    set(CG_ENABLE_WEBRTC OFF)
  endif()
endif()

if (NOT CG_ENABLE_WEBRTC)
  target_compile_definitions(cg-player PRIVATE CG_ENABLE_WEBRTC=0)
endif()

# ---- 链接 ----
target_link_libraries(cg-player PRIVATE
  d3d11 dxgi d2d1 dwrite dxguid
  ole32 ws2_32 winmm user32 gdi32
  winhttp       # 控制面会话心跳（可选 --control）
  d3dcompiler   # 运行时编译内嵌 HLSL
  ${AVCODEC_LIBRARY} ${AVUTIL_LIBRARY} ${SWSCALE_LIBRARY}
  ${OPUS_LIBRARY}
)

# 把 FFmpeg / Opus 的动态库拷到输出目录，便于直接运行（静态库时为空操作）
foreach(_cg_dep ${AVCODEC_LIBRARY} ${AVUTIL_LIBRARY} ${SWSCALE_LIBRARY} ${OPUS_LIBRARY})
  get_filename_component(_cg_dep_dir "${_cg_dep}" DIRECTORY)
  file(GLOB _cg_dep_dlls "${_cg_dep_dir}/*.dll")
  if (_cg_dep_dlls)
    add_custom_command(TARGET cg-player POST_BUILD
      COMMAND ${CMAKE_COMMAND} -E copy_if_different ${_cg_dep_dlls} "$<TARGET_FILE_DIR:cg-player>"
      COMMENT "复制第三方 DLL 到输出目录")
  endif()
endforeach()
