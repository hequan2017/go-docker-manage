cmake_minimum_required(VERSION 3.20)
project(cg-client LANGUAGES CXX)

# Windows 客户端：登录 + 大厅 + 启动器，真正播放交给同目录的 cg-player.exe。
# 在 macOS/Linux 上配置会给出警告（无法编译），仅用于源码走查。

if(NOT WIN32)
  message(WARNING "cg-client 只能在 Windows 上构建；当前平台用于源码检查。")
endif()

add_executable(cg-client WIN32
  src/main.cpp
  src/app.cpp
  src/api.cpp
  src/config.cpp
  src/json.cpp
  src/quality.cpp
  src/ui.cpp
  src/util.cpp
)

target_compile_features(cg-client PRIVATE cxx_std_17)
target_compile_definitions(cg-client PRIVATE
  UNICODE
  _UNICODE
  WIN32_LEAN_AND_MEAN
  NOMINMAX
)
target_link_libraries(cg-client PRIVATE
  d2d1
  dwrite
  winhttp
  user32
  gdi32
  shell32
  ole32
)

if(MSVC)
  target_compile_options(cg-client PRIVATE /W4 /utf-8 /permissive-)
else()
  target_compile_options(cg-client PRIVATE -Wall -Wextra)
endif()

set_target_properties(cg-client PROPERTIES OUTPUT_NAME "cg-client")
