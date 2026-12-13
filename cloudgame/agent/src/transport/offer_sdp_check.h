// offer SDP 自检（纯字符串扫描，不依赖 libwebrtc）：确认 H264 的 payload/fmtp/rtcp-fb
// 与 DataChannel 的 m=application 真的出现在 offer 里，避免联调期靠猜。
// 单独成文件的目的：这段逻辑可以在非 Windows 主机上直接跑测试。
#pragma once

#include <string>
#include <vector>

namespace cg {

struct OfferSdpSummary {
  std::vector<std::string> media_order;  // 视频 m-line 的 payload 顺序，例如 {"96(H264)","97(H264)"}
  std::vector<std::string> h264_pts;
  std::vector<std::string> vp8_pts;
  std::string h264_fmtp;                 // 首个 H264 PT 的 fmtp 参数
  bool h264_profile_level_id = false;
  bool h264_packetization_mode_1 = false;
  bool h264_nack = false;
  bool h264_nack_pli = false;
  bool has_application = false;
  int sctp_port = 0;
};

// 扫描 SDP 文本，提取视频 payload 顺序、H264 fmtp/rtcp-fb 与 DataChannel 信息。
OfferSdpSummary ParseOfferSdp(const std::string& sdp);

// 解析并写日志：缺 H264 / 缺 profile-level-id / 缺 nack/pli / 缺 m=application 时告警。
void LogOfferSdp(const std::string& sdp);

}  // namespace cg
