#include "config.h"

#include <windows.h>

#include "json.h"
#include "quality.h"
#include "util.h"

namespace cg {
namespace {

std::wstring ReadEnv(const wchar_t* name) {
  DWORD need = GetEnvironmentVariableW(name, nullptr, 0);
  if (need == 0) return std::wstring();
  std::wstring value(static_cast<size_t>(need), L'\0');
  DWORD written = GetEnvironmentVariableW(name, &value[0], need);
  if (written == 0 || written >= need) return std::wstring();
  value.resize(static_cast<size_t>(written));
  return value;
}

}  // namespace

std::wstring Config::DefaultDir() {
  std::wstring appData = ReadEnv(L"APPDATA");
  if (!appData.empty()) return JoinPath(appData, L"cg-client");
  // 极简环境（服务账户等）下退回 exe 目录，避免配置写不进去。
  return JoinPath(GetExeDir(), L"cg-client-data");
}

std::wstring Config::Path() const {
  return JoinPath(DefaultDir(), L"config.json");
}

bool Config::Load() {
  std::string raw;
  if (!ReadFileUtf8(Path(), raw)) return false;
  json::Value root;
  std::string err;
  if (!json::Parse(raw, root, err) || !root.IsObject()) return false;

  std::wstring url = ToWide(root.GetString("serverUrl"));
  if (!url.empty()) serverUrl = url;
  token = ToWide(root.GetString("token"));
  lastUsername = ToWide(root.GetString("lastUsername"));
  playerPath = ToWide(root.GetString("playerPath"));
  const std::wstring loadedQuality = ToWide(root.GetString("quality"));
  if (!loadedQuality.empty()) quality = loadedQuality;
  NormalizeServerUrl();
  if (!IsSupportedQuality(quality)) quality = kDefaultQuality;
  return true;
}

bool Config::Save() const {
  if (!EnsureDirectory(DefaultDir())) return false;
  json::Value root = json::Value::MakeObject();
  root.Set("serverUrl", json::Value::MakeString(ToUtf8(serverUrl)));
  root.Set("token", json::Value::MakeString(ToUtf8(token)));
  root.Set("lastUsername", json::Value::MakeString(ToUtf8(lastUsername)));
  root.Set("playerPath", json::Value::MakeString(ToUtf8(playerPath)));
  root.Set("quality", json::Value::MakeString(ToUtf8(quality)));
  std::string text = json::Stringify(root);
  text.push_back('\n');
  return WriteFileUtf8(Path(), text);
}

void Config::NormalizeServerUrl() {
  serverUrl = TrimW(serverUrl);
  if (serverUrl.empty()) {
    serverUrl = L"http://127.0.0.1:8090";
    return;
  }
  if (HasPrefixIW(serverUrl, L"http://")) {
    // 协议统一小写：播放器校验 --control 时只认 http://、https:// 前缀。
    serverUrl = L"http://" + serverUrl.substr(7);
  } else if (HasPrefixIW(serverUrl, L"https://")) {
    serverUrl = L"https://" + serverUrl.substr(8);
  } else {
    serverUrl = L"http://" + serverUrl;
  }
  while (!serverUrl.empty() && serverUrl.back() == L'/') {
    serverUrl.pop_back();
  }
}

}  // namespace cg
