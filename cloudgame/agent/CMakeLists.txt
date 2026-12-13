cmake_minimum_required(VERSION 3.24)
project(cg-agent LANGUAGES CXX)

# Windows 实例 agent：DXGI 采集 + NVENC 编码 + WASAPI 回环 + (libwebrtc | 裸 UDP)
if(NOT WIN32)
  message(FATAL_ERROR "cg-agent 仅支持 Windows（DXGI / WASAPI / NVENC）。当前系统: ${CMAKE_SYSTEM_NAME}")
endif()

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if(NOT CMAKE_BUILD_TYPE AND NOT CMAKE_CONFIGURATION_TYPES)
  set(CMAKE_BUILD_TYPE Release CACHE STRING "构建类型" FORCE)
endif()

# ---------------------------------------------------------------- 编译开关
option(CG_ENABLE_WEBRTC "启用 libwebrtc 传输（找不到库时自动关闭并回退 UDP）" ON)
option(CG_ZERO_COPY "启用 D3D11 NV12 纹理零拷贝（依赖 WebRTC，当前仍需回读）" OFF)
option(CG_MSVC_STATIC_RUNTIME "使用 /MT 静态 CRT（必须与 libwebrtc 的 CRT 一致）" OFF)
set(CG_TRANSPORT "webrtc" CACHE STRING "默认传输: webrtc 或 udp（运行时可用 --transport 覆盖）")
set_property(CACHE CG_TRANSPORT PROPERTY STRINGS webrtc udp)

set(CG_FFMPEG_ROOT "" CACHE PATH "FFmpeg 根目录（含 include/ 与 lib/；vcpkg 可留空）")
set(CG_OPUS_ROOT "" CACHE PATH "Opus 根目录（含 include/ 与 lib/；vcpkg 可留空）")
set(CG_WEBRTC_ROOT "" CACHE PATH "libwebrtc 根目录（含 include/ 与 webrtc.lib）")

if(CG_MSVC_STATIC_RUNTIME)
  set(CMAKE_MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>")
endif()

# ---------------------------------------------------------------- FFmpeg
if(CG_FFMPEG_ROOT)
  list(APPEND CMAKE_PREFIX_PATH "${CG_FFMPEG_ROOT}")
endif()
find_path(CG_FFMPEG_INCLUDE_DIR
  NAMES libavcodec/avcodec.h
  HINTS "${CG_FFMPEG_ROOT}" "${CG_FFMPEG_ROOT}/include" ENV FFMPEG_DIR
  PATH_SUFFIXES include include/ffmpeg ffmpeg)
foreach(_dep avcodec avutil swscale swresample)
  find_library(CG_${_dep}_LIB
    NAMES ${_dep}
    HINTS "${CG_FFMPEG_ROOT}" "${CG_FFMPEG_ROOT}/lib" "${CG_FFMPEG_ROOT}/lib/x64" "${CG_FFMPEG_ROOT}/bin")
endforeach()
if(NOT CG_FFMPEG_INCLUDE_DIR OR NOT CG_avcodec_LIB OR NOT CG_avutil_LIB OR NOT CG_swscale_LIB OR NOT CG_swresample_LIB)
  message(FATAL_ERROR
    "找不到 FFmpeg（需要 avcodec/avutil/swscale/swresample，且带 h264_nvenc）。\n"
    "推荐: vcpkg install ffmpeg:x64-windows 并配置 -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake\n"
    "或解压 FFmpeg 后传 -DCG_FFMPEG_ROOT=<目录>（目录下应有 include/libavcodec/avcodec.h 与 lib/avcodec.lib）")
endif()

# ---------------------------------------------------------------- Opus
if(CG_OPUS_ROOT)
  list(APPEND CMAKE_PREFIX_PATH "${CG_OPUS_ROOT}")
endif()
find_path(CG_OPUS_INCLUDE_DIR NAMES opus/opus.h opus.h
  HINTS "${CG_OPUS_ROOT}" "${CG_OPUS_ROOT}/include")
find_library(CG_OPUS_LIB NAMES opus
  HINTS "${CG_OPUS_ROOT}" "${CG_OPUS_ROOT}/lib" "${CG_OPUS_ROOT}/bin")
if(NOT CG_OPUS_INCLUDE_DIR OR NOT CG_OPUS_LIB)
  message(FATAL_ERROR
    "找不到 Opus。推荐: vcpkg install opus:x64-windows，或传 -DCG_OPUS_ROOT=<目录>（含 include/opus/opus.h）")
endif()

# ---------------------------------------------------------------- libwebrtc
set(CG_WEBRTC_FOUND OFF)
if(CG_ENABLE_WEBRTC)
  if(CG_WEBRTC_ROOT)
    list(APPEND CMAKE_PREFIX_PATH "${CG_WEBRTC_ROOT}")
  endif()
  find_path(CG_WEBRTC_INCLUDE_DIR NAMES api/peer_connection_interface.h
    HINTS "${CG_WEBRTC_ROOT}" "${CG_WEBRTC_ROOT}/include" PATH_SUFFIXES include)
  find_library(CG_WEBRTC_LIB NAMES webrtc
    HINTS "${CG_WEBRTC_ROOT}" "${CG_WEBRTC_ROOT}/lib" "${CG_WEBRTC_ROOT}/out/Default/obj"
    PATH_SUFFIXES lib x64/Release)
  if(CG_WEBRTC_INCLUDE_DIR AND CG_WEBRTC_LIB)
    set(CG_WEBRTC_FOUND ON)
  else()
    message(WARNING
      "未找到 libwebrtc（CG_WEBRTC_ROOT=\"${CG_WEBRTC_ROOT}\"），自动关闭 CG_ENABLE_WEBRTC，仅编译裸 UDP 传输。\n"
      "启用 WebRTC：用 GN 构建 libwebrtc（M120/M125）后传 -DCG_WEBRTC_ROOT=<libwebrtc 根目录>")
    set(CG_ENABLE_WEBRTC OFF)
  endif()
endif()
if(NOT CG_ENABLE_WEBRTC AND CG_ZERO_COPY)
  message(WARNING "CG_ZERO_COPY=ON 需要 WebRTC 帧缓冲，已自动关闭零拷贝")
  set(CG_ZERO_COPY OFF)
endif()

if(NOT CG_TRANSPORT STREQUAL "webrtc" AND NOT CG_TRANSPORT STREQUAL "udp")
  message(FATAL_ERROR "CG_TRANSPORT 只支持 webrtc 或 udp，当前为 ${CG_TRANSPORT}")
endif()
if(CG_TRANSPORT STREQUAL "webrtc" AND NOT CG_ENABLE_WEBRTC)
  message(WARNING "CG_TRANSPORT=webrtc 但未启用 WebRTC，默认传输回退为 udp")
  set(CG_TRANSPORT "udp")
endif()

message(STATUS "cg-agent: webrtc=${CG_ENABLE_WEBRTC} zero-copy=${CG_ZERO_COPY} transport=${CG_TRANSPORT}")

# ---------------------------------------------------------------- 目标
set(CG_AGENT_SOURCES
  src/main.cpp
  src/app.cpp
  src/config.cpp
  src/util/log.cpp
  src/util/mini_json.cpp
  src/util/win_util.cpp
  src/util/d3d11_context_lock.cpp
  src/net/ws_client.cpp
  src/net/udp_sender.cpp
  src/capture/frame_queue.cpp
  src/capture/dxgi_capture.cpp
  src/capture/cursor_compose.cpp
  src/encode/nvenc_core.cpp
  src/audio/wasapi_loopback.cpp
  src/audio/opus_encoder.cpp
  src/input/input_injector.cpp
  src/metrics/metrics.cpp
  src/adapt/quality_tiers.cpp
  src/transport/udp_transport.cpp
  src/transport/offer_sdp_check.cpp
)

add_executable(cg-agent ${CG_AGENT_SOURCES})

if(CG_ENABLE_WEBRTC)
  target_sources(cg-agent PRIVATE
    src/transport/webrtc_transport.cpp
    src/transport/webrtc_encoder.cpp
    src/transport/d3d11_video_frame_buffer.cpp
  )
endif()

# 控制台子系统（保留 stdout/stderr），不是 WIN32 GUI 程序
target_include_directories(cg-agent PRIVATE
  "${CMAKE_CURRENT_SOURCE_DIR}/src"
  "${CMAKE_CURRENT_SOURCE_DIR}/../protocol"
  "${CG_FFMPEG_INCLUDE_DIR}"
  "${CG_OPUS_INCLUDE_DIR}"
)
if(CG_ENABLE_WEBRTC)
  target_include_directories(cg-agent PRIVATE "${CG_WEBRTC_INCLUDE_DIR}")
endif()

if(CG_ENABLE_WEBRTC)
  set(CG_WEBRTC_DEFINE 1)
else()
  set(CG_WEBRTC_DEFINE 0)
endif()
if(CG_ZERO_COPY)
  set(CG_ZERO_COPY_DEFINE 1)
else()
  set(CG_ZERO_COPY_DEFINE 0)
endif()
if(CG_TRANSPORT STREQUAL "udp")
  set(CG_TRANSPORT_DEFAULT_UDP 1)
else()
  set(CG_TRANSPORT_DEFAULT_UDP 0)
endif()

target_compile_definitions(cg-agent PRIVATE
  NOMINMAX
  WIN32_LEAN_AND_MEAN
  _CRT_SECURE_NO_WARNINGS
  UNICODE
  _UNICODE
  CG_ENABLE_WEBRTC=${CG_WEBRTC_DEFINE}
  CG_ZERO_COPY=${CG_ZERO_COPY_DEFINE}
  CG_DEFAULT_TRANSPORT_UDP=${CG_TRANSPORT_DEFAULT_UDP}
)

if(MSVC)
  # 源码含中文注释与日志，必须 /utf-8，否则 MSVC 会按本地代码页解释
  target_compile_options(cg-agent PRIVATE /utf-8 /W4 /permissive- /EHsc /MP)
  target_compile_options(cg-agent PRIVATE /wd4996)
endif()

set(CG_SYSTEM_LIBS d3d11 dxgi ole32 oleaut32 uuid ws2_32 winmm)
if(CG_ENABLE_WEBRTC)
  # libwebrtc Windows 静态库常见的系统依赖
  list(APPEND CG_SYSTEM_LIBS
    secur32 crypt32 iphlpapi shlwapi userenv version
    dmoguids wmcodecdspuuid msdmo strmiids amstrmid avrt dxguid user32 gdi32)
endif()

target_link_libraries(cg-agent PRIVATE
  "${CG_avcodec_LIB}"
  "${CG_avutil_LIB}"
  "${CG_swscale_LIB}"
  "${CG_swresample_LIB}"
  "${CG_OPUS_LIB}"
  ${CG_SYSTEM_LIBS}
)
if(CG_ENABLE_WEBRTC)
  target_link_libraries(cg-agent PRIVATE "${CG_WEBRTC_LIB}")
endif()

# 构建后把 FFmpeg/Opus 的 DLL 拷到输出目录，方便直接运行（仅当这些目录存在时）
if(WIN32)
  set(CG_RUNTIME_DLL_DIRS "${CG_FFMPEG_ROOT}/bin" "${CG_OPUS_ROOT}/bin")
  foreach(_dir ${CG_RUNTIME_DLL_DIRS})
    if(EXISTS "${_dir}")
      file(GLOB _dlls "${_dir}/*.dll")
      if(_dlls)
        add_custom_command(TARGET cg-agent POST_BUILD
          COMMAND ${CMAKE_COMMAND} -E copy_if_different ${_dlls} "$<TARGET_FILE_DIR:cg-agent>"
          COMMENT "拷贝运行时 DLL 到输出目录")
      endif()
    endif()
  endforeach()
endif()

source_group(TREE "${CMAKE_CURRENT_SOURCE_DIR}/src" PREFIX src FILES ${CG_AGENT_SOURCES})
