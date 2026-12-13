// 客户端本地配置：服务器地址、登录令牌、播放器路径，落在 %APPDATA%\cg-client\config.json。
#pragma once

#include <string>

#include "quality.h"

namespace cg {

class Config {
 public:
  std::wstring serverUrl = L"http://127.0.0.1:8090";
  std::wstring token;         // JWT
  std::wstring lastUsername;  // 上次登录的用户名，仅用于回填输入框
  std::wstring playerPath;    // 可选：cg-player.exe 完整路径
  std::wstring quality = kDefaultQuality;

  // 配置目录：%APPDATA%\cg-client（无 APPDATA 时退化到 exe 目录）。
  static std::wstring DefaultDir();
  std::wstring Path() const;

  // 读取失败（文件不存在/格式错误）时保留默认值并返回 false。
  bool Load();
  bool Save() const;

  // 规范化服务器地址：补 http:// 前缀、去掉末尾斜杠；非法时回退默认值。
  void NormalizeServerUrl();
};

}  // namespace cg
