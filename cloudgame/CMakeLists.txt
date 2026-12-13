cmake_minimum_required(VERSION 3.24)
project(cloudgame LANGUAGES CXX)

# Windows 专用工程；在 macOS/Linux 上仅做源码检查时不会进入子目录。
if (WIN32)
  add_subdirectory(agent)
  add_subdirectory(player)
  add_subdirectory(client-win)
  add_subdirectory(tools/latency-flash)
endif()