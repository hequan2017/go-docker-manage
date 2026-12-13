#include "transport/offer_sdp_check.h"

#include <cstdlib>

#include "util/log.h"

namespace cg {
namespace {

std::string TrimLine(std::string line) {
  while (!line.empty() && (line.back() == '\r' || line.back() == ' ')) line.pop_back();
  return line;
}

std::vector<std::string> SplitSpaces(const std::string& text) {
  std::vector<std::string> out;
  size_t i = 0;
  while (i < text.size()) {
    while (i < text.size() && text[i] == ' ') ++i;
    const size_t start = i;
    while (i < text.size() && text[i] != ' ') ++i;
    if (i > start) out.push_back(text.substr(start, i - start));
  }
  return out;
}

}  // namespace

OfferSdpSummary ParseOfferSdp(const std::string& sdp) {
  OfferSdpSummary summary;
  // payload type 是 0..127 的整数：用定长数组映射 codec，避免每行查找 map。
  std::vector<std::string> pt_codec(128);
  std::vector<std::string> current_video_pts;
  bool in_video = false;

  size_t pos = 0;
  while (pos <= sdp.size()) {
    const size_t end = sdp.find('\n', pos);
    const std::string line = TrimLine(sdp.substr(pos, end == std::string::npos ? std::string::npos : end - pos));
    if (line.rfind("m=", 0) == 0) {
      in_video = line.rfind("m=video ", 0) == 0;
      if (line.rfind("m=application ", 0) == 0) summary.has_application = true;
    } else if (in_video && line.rfind("a=rtpmap:", 0) == 0) {
      // a=rtpmap:96 H264/90000
      const std::string rest = line.substr(9);
      const size_t space = rest.find(' ');
      if (space != std::string::npos) {
        const int pt = std::atoi(rest.substr(0, space).c_str());
        const std::vector<std::string> parts = SplitSpaces(rest.substr(space + 1));
        if (pt >= 0 && pt < 128 && !parts.empty()) {
          const size_t slash = parts[0].find('/');
          pt_codec[static_cast<size_t>(pt)] = slash == std::string::npos ? parts[0] : parts[0].substr(0, slash);
          current_video_pts.push_back(rest.substr(0, space));
        }
      }
    } else if (in_video && line.rfind("a=fmtp:", 0) == 0) {
      const std::string rest = line.substr(7);
      const size_t space = rest.find(' ');
      if (space != std::string::npos) {
        const int pt = std::atoi(rest.substr(0, space).c_str());
        const std::string params = rest.substr(space + 1);
        const std::string codec = (pt >= 0 && pt < 128) ? pt_codec[static_cast<size_t>(pt)] : std::string();
        if (codec == "H264" && summary.h264_fmtp.empty()) summary.h264_fmtp = params;
        if (params.find("profile-level-id=") != std::string::npos) summary.h264_profile_level_id = true;
        if (params.find("packetization-mode=1") != std::string::npos) summary.h264_packetization_mode_1 = true;
      }
    } else if (in_video && line.rfind("a=rtcp-fb:", 0) == 0) {
      const std::string rest = line.substr(10);
      const size_t space = rest.find(' ');
      if (space != std::string::npos) {
        const int pt = std::atoi(rest.substr(0, space).c_str());
        const std::string fb = rest.substr(space + 1);
        const std::string codec = (pt >= 0 && pt < 128) ? pt_codec[static_cast<size_t>(pt)] : std::string();
        if (codec == "H264") {
          if (fb == "nack") summary.h264_nack = true;
          if (fb == "nack pli") summary.h264_nack_pli = true;
        }
      }
    } else if (line.rfind("a=sctp-port:", 0) == 0) {
      summary.sctp_port = std::atoi(line.substr(12).c_str());
    }
    if (end == std::string::npos) break;
    pos = end + 1;
  }

  for (const std::string& pt : current_video_pts) {
    const int index = std::atoi(pt.c_str());
    const std::string codec = (index >= 0 && index < 128) ? pt_codec[static_cast<size_t>(index)] : std::string();
    summary.media_order.push_back(pt + "(" + (codec.empty() ? "?" : codec) + ")");
    if (codec == "H264") summary.h264_pts.push_back(pt);
    if (codec == "VP8") summary.vp8_pts.push_back(pt);
  }
  return summary;
}

void LogOfferSdp(const std::string& sdp) {
  const OfferSdpSummary summary = ParseOfferSdp(sdp);
  std::string order;
  for (const std::string& item : summary.media_order) {
    if (!order.empty()) order += ",";
    order += item;
  }
  CG_LOG_INFO("offer SDP 自检（%zu 字节）：视频 PT 顺序=[%s]，H264 fmtp=[%s]，rtcp-fb nack=%d/pli=%d，"
              "m=application=%d sctp-port=%d",
              sdp.size(), order.c_str(), summary.h264_fmtp.c_str(), static_cast<int>(summary.h264_nack),
              static_cast<int>(summary.h264_nack_pli), static_cast<int>(summary.has_application), summary.sctp_port);
  if (summary.h264_pts.empty()) {
    CG_LOG_ERROR("offer 里没有 H264：检查 CG_WEBRTC_ROOT 的 libwebrtc 是否用 rtc_use_h264=true 构建");
  } else {
    if (!summary.h264_profile_level_id || !summary.h264_packetization_mode_1) {
      CG_LOG_WARN("H264 fmtp 缺少 profile-level-id 或 packetization-mode=1，部分播放端会拒绝协商");
    }
    if (!summary.h264_nack || !summary.h264_nack_pli) {
      CG_LOG_WARN("H264 缺少 rtcp-fb nack / nack pli：丢包重传与 PLI 关键帧请求可能不生效");
    }
  }
  if (!summary.vp8_pts.empty()) {
    CG_LOG_WARN("offer 里同时出现 VP8（%zu 个 PT）：H264 必须先于 VP8 出现，否则播放端可能选错编码",
                summary.vp8_pts.size());
  }
  if (!summary.has_application || summary.sctp_port == 0) {
    CG_LOG_WARN("offer 缺少 m=application/a=sctp-port：DataChannel（input/input-fast）不会建立");
  }
}

}  // namespace cg
