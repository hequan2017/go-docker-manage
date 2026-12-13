/* 云游戏 Web 播放器（无构建、无框架）
 * 链路：WebSocket 信令（signaling）+ WebRTC 媒体 + DataChannel 输入。
 * 契约：cloudgame/docs/protocol.md、cloudgame/docs/control-api.md、cloudgame/protocol/wire.h。
 *
 * URL 参数：
 *   ws      必填，signaling 的 WebSocket 地址，例如 ws://127.0.0.1:8443/ws
 *   token   必填，播放端令牌（player 角色），会拼到 ws 的 ?token= 上
 *   session 选填，会话 ID；缺省时从 token 的 payload.sid 解析
 *   dc      auto | negotiated，DataChannel 模式，默认 auto（等待 agent 建立输入通道）
 *   input   auto | ws | datachannel，输入传输方式，默认 auto（优先 DataChannel，回退 WS 二进制帧）
 */
(function () {
  'use strict';

  var VERSION = '1.0.0';
  // 22 字节 InputEvent，见 wire.h。字段偏移：type 0 / reserved 1 / flags 2 / code 4 / x 6 / y 10 / wheel 14 / seq 18
  var INPUT_SIZE = 22;
  var INPUT_TYPE = { key: 1, mouseMove: 2, mouseButton: 3, mouseWheel: 4, gamepad: 5, focus: 6 };
  var INPUT_FLAG = { down: 1, up: 2, relative: 4 };
  // DOM MouseEvent.button（0 左 1 中 2 右）→ 协议 code（0 左 1 右 2 中）
  var MOUSE_CODE = { 0: 0, 1: 2, 2: 1 };
  var PING_INTERVAL_MS = 5000;
  var STATS_INTERVAL_MS = 1000;
  var RECONNECT_MAX_MS = 15000;
  var KEYFRAME_INTERVAL_MS = 1000;

  var STATE_TEXT = {
    'new': '未开始',
    connecting: '连接中',
    checking: '检查中',
    connected: '已连接',
    completed: '已完成',
    disconnected: '已断开',
    failed: '失败',
    closed: '已关闭'
  };

  var ui = {};
  var state = {
    cfg: null,
    ws: null,
    wsOpen: false,
    wsRttMs: 0,
    lastPingAt: 0,
    reconnect: { attempt: 0, timer: 0 },
    timers: { ping: 0, stats: 0, render: 0 },
    fatal: false,
    agentOnline: false,
    pc: null,
    pcState: 'new',
    iceState: 'new',
    remoteFingerprint: '',
    remoteStream: null,
    iceServers: [],
    pendingIce: [],
    channels: { input: null, fast: null },
    streamInfo: null,
    agentStats: null,
    mediaFlowing: false,
    stats: {
      fps: 0,
      bitrateKbps: 0,
      rttMs: 0,
      jitterMs: 0,
      packetLoss: 0,
      packetsLost: 0,
      width: 0,
      height: 0
    },
    prev: { bytes: 0, frames: 0, at: 0 },
    pointerLocked: false,
    lastKeyframeAt: 0,
    muted: true,
    userMuted: false,
    seq: 0,
    stageFocused: false,
    pendingMove: null,
    moveScheduled: false,
    pressedButtons: {},
    pressedKeys: {},
    // offer 序号：agent 重启/ICE 重启可能连续发 offer，旧的处理流程必须主动让位，避免交叉协商。
    offerSeq: 0,
    // 是否已经收到过 ready；用于识别“握手就失败”的令牌/地址问题。
    readyReceived: false,
    connectFailures: 0
  };

  var frameToken = 0;
  var toastTimer = 0;

  // ==================== 启动 ====================

  function boot() {
    cacheDom();
    bindUi();
    state.cfg = readConfig();
    if (!state.cfg.ws) {
      failFatal('缺少 ws 参数', '请使用 ?ws=<wsUrl>&token=<token>&session=<sessionId> 打开播放器。');
      return;
    }
    if (!state.cfg.token) {
      failFatal('缺少 token 参数', '播放地址需要 ?token=<播放端令牌>，请从控制面重新获取。');
      return;
    }
    var scheme = '';
    try {
      scheme = new URL(state.cfg.ws).protocol;
    } catch (err) {
      scheme = '';
    }
    if (scheme !== 'ws:' && scheme !== 'wss:') {
      failFatal('ws 参数不合法', '信令地址必须是 ws:// 或 wss://，当前为：' + state.cfg.ws);
      return;
    }
    if (!state.cfg.sessionId) {
      failFatal('缺少会话 ID', 'URL 没有 session 参数，且无法从 token 的 payload 中解析出 sid。');
      return;
    }
    // session 参数必须与令牌 payload 的 sid 一致（控制面签发的是 sessionNo），
    // 否则 signaling 只会回 4004/session_mismatch，这里提前给出可读提示。
    if (state.cfg.tokenSession && state.cfg.sessionId !== state.cfg.tokenSession) {
      failFatal(
        '会话参数不一致',
        'URL 的 session=' + state.cfg.sessionId + ' 与播放令牌中的 sid=' + state.cfg.tokenSession +
          ' 不一致，请使用控制面返回的 sessionNo（如 CG202612130001）。'
      );
      return;
    }
    updateSoundButton();
    updateFullscreenButton();
    startRenderLoop();
    startStatsLoop();
    connectSignaling();
  }

  function readConfig() {
    var query = new URLSearchParams(window.location.search);
    var token = query.get('token') || '';
    var sessionId = query.get('session') || '';
    var tokenSession = sessionIdFromToken(token);
    if (!sessionId) sessionId = sessionIdFromToken(token);
    return {
      ws: query.get('ws') || '',
      token: token,
      sessionId: sessionId,
      tokenSession: tokenSession,
      dc: (query.get('dc') || 'auto').toLowerCase(),
      input: (query.get('input') || 'auto').toLowerCase()
    };
  }

  // 令牌格式：base64url(payload).base64url(sig)，payload 为 {"sid","role","exp"}
  function sessionIdFromToken(token) {
    try {
      var part = (token || '').split('.')[0];
      if (!part) return '';
      var b64 = part.replace(/-/g, '+').replace(/_/g, '/');
      while (b64.length % 4 !== 0) b64 += '=';
      var binary = window.atob(b64);
      var bytes = new Uint8Array(binary.length);
      for (var i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
      var payload = JSON.parse(new TextDecoder().decode(bytes));
      return payload.sid || payload.sessionId || '';
    } catch (err) {
      return '';
    }
  }

  function cacheDom() {
    ui.stage = document.getElementById('stage');
    ui.video = document.getElementById('video');
    ui.hudFps = document.getElementById('hud-fps');
    ui.hudBitrate = document.getElementById('hud-bitrate');
    ui.hudRtt = document.getElementById('hud-rtt');
    ui.hudLoss = document.getElementById('hud-loss');
    ui.hudRes = document.getElementById('hud-res');
    ui.panel = document.getElementById('panel');
    ui.panelBody = document.getElementById('panel-body');
    ui.overlay = document.getElementById('overlay');
    ui.overlayTitle = document.getElementById('overlay-title');
    ui.overlayDesc = document.getElementById('overlay-desc');
    ui.overlaySpinner = document.getElementById('overlay-spinner');
    ui.overlayRetry = document.getElementById('overlay-retry');
    ui.hint = document.getElementById('hint');
    ui.toast = document.getElementById('toast');
    ui.toolbar = document.getElementById('toolbar');
    ui.btnSound = document.getElementById('btn-sound');
    ui.btnFullscreen = document.getElementById('btn-fullscreen');
    ui.btnReconnect = document.getElementById('btn-reconnect');
  }

  function bindUi() {
    ui.stage.addEventListener('mousedown', onMouseDown);
    ui.stage.addEventListener('mousemove', onMouseMove);
    ui.stage.addEventListener('wheel', onWheel, { passive: false });
    ui.stage.addEventListener('contextmenu', function (event) { event.preventDefault(); });
    ui.stage.addEventListener('keydown', onKeyDown);
    ui.stage.addEventListener('keyup', onKeyUp);
    ui.stage.addEventListener('focus', onStageFocus);
    ui.stage.addEventListener('blur', onStageBlur);
    window.addEventListener('mouseup', onWindowMouseUp);
    window.addEventListener('blur', onWindowBlur);
    document.addEventListener('pointerlockchange', onPointerLockChange);
    document.addEventListener('fullscreenchange', onFullscreenChange);
    ui.video.addEventListener('loadeddata', function () {
      if (ui.video.videoWidth > 0) onFirstFrame();
    });
    ui.video.addEventListener('playing', function () {
      if (ui.video.videoWidth > 0) onFirstFrame();
    });
    ui.btnSound.addEventListener('click', function () { toggleSound(); focusStage(); });
    ui.btnFullscreen.addEventListener('click', function () { toggleFullscreen(); focusStage(); });
    ui.btnReconnect.addEventListener('click', function () { manualReconnect(); });
    ui.overlayRetry.addEventListener('click', function () {
      state.fatal = false;
      manualReconnect();
    });
  }

  function focusStage() {
    try {
      ui.stage.focus({ preventScroll: true });
    } catch (err) {
      try { ui.stage.focus(); } catch (err2) { /* 忽略 */ }
    }
  }

  // ==================== 叠层 / 提示 ====================

  function setText(node, text) {
    if (!node) return;
    if (node.textContent !== text) node.textContent = text;
  }

  function showOverlay(title, desc, spinner, retryable, isError) {
    if (!ui.overlay) return;
    ui.overlay.hidden = false;
    ui.overlay.classList.toggle('is-error', !!isError);
    setText(ui.overlayTitle, title);
    setText(ui.overlayDesc, desc || '');
    ui.overlaySpinner.hidden = !spinner;
    ui.overlayRetry.hidden = !retryable;
  }

  function hideOverlay() {
    if (ui.overlay) ui.overlay.hidden = true;
  }

  // 媒体已在播放时不再用整屏叠层挡住画面，只弹 toast。
  function setWaiting(title, desc) {
    if (state.mediaFlowing) {
      toast(desc, 'info');
      return;
    }
    showOverlay(title, desc, true, false, false);
  }

  function failFatal(title, desc) {
    state.fatal = true;
    clearTimeout(state.reconnect.timer);
    closeSignaling();
    closePeer();
    showOverlay(title, desc, false, true, true);
    notifyEvent('error', title + '：' + (desc || ''));
  }

  function toast(text, kind) {
    if (!ui.toast || !text) return;
    ui.toast.textContent = text;
    ui.toast.className = 'toast toast-' + (kind || 'info');
    ui.toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(function () { ui.toast.hidden = true; }, 5000);
  }

  function updatePointerHint() {
    if (!ui.hint) return;
    ui.hint.hidden = !(state.mediaFlowing && !state.pointerLocked);
  }

  // ==================== 信令 ====================

  function signalingUrl() {
    var url = new URL(state.cfg.ws);
    url.searchParams.set('token', state.cfg.token);
    return url.toString();
  }

  function connectSignaling() {
    if (state.fatal) return;
    clearTimeout(state.reconnect.timer);
    closeSignaling();

    var ws;
    try {
      ws = new WebSocket(signalingUrl());
    } catch (err) {
      scheduleReconnect('无法创建 WebSocket 连接');
      return;
    }
    state.ws = ws;
    ws.binaryType = 'arraybuffer';

    ws.onopen = function () {
      state.wsOpen = true;
      state.reconnect.attempt = 0;
      state.readyReceived = false;
      sendJson({ type: 'hello', sessionId: state.cfg.sessionId, role: 'player', client: 'web-player/' + VERSION });
      startPing();
      if (!state.mediaFlowing) {
        showOverlay('等待云端实例', '信令已连接，等待 agent 加入房间…', true, false, false);
      }
      renderPanel();
    };

    ws.onmessage = function (event) {
      if (typeof event.data === 'string') {
        handleSignalText(event.data);
      } else {
        // 协议只定义了 player → agent 的二进制输入帧，反向出现说明对端实现异常。
        console.debug('[player] 收到未预期的二进制信令帧', event.data);
      }
    };

    ws.onclose = function (event) {
      state.wsOpen = false;
      stopPing();
      if (state.ws === ws) state.ws = null;
      if (state.fatal) return;
      if (event.code === 4001) {
        failFatal('已在别处连接', '同一会话的播放端被新连接替换，请关闭其他播放页面后重试。');
        return;
      }
      if (event.code === 4004) {
        failFatal('信令校验失败', 'hello 或令牌不合法，请到控制面重新获取播放地址。');
        return;
      }
      if (event.code === 4003) {
        scheduleReconnect('信令服务重启');
        return;
      }
      if (event.code === 4002) {
        scheduleReconnect('连接被服务端判定为慢客户端');
        return;
      }
      var reason = event.reason ? '（' + event.reason + '）' : '';
      // 握手阶段（还没收到 ready）反复异常断开，通常是 HTTP 401（令牌过期）或地址不可达；
      // 浏览器拿不到握手状态码，只能根据连续失败给出提示，仍保留重试能力。
      if (!state.readyReceived) {
        state.connectFailures += 1;
      } else {
        state.connectFailures = 0;
      }
      var hint = '';
      if (!state.readyReceived && state.connectFailures >= 3) {
        hint = '播放令牌可能已过期或地址不可达，请返回控制面重新进入会话';
      }
      scheduleReconnect('信令连接已断开' + reason, hint);
    };

    ws.onerror = function () {
      // 浏览器随后一定会触发 onclose，这里不重复处理，避免重复重连。
    };
  }

  function closeSignaling() {
    stopPing();
    var ws = state.ws;
    state.ws = null;
    state.wsOpen = false;
    if (!ws) return;
    try {
      ws.onopen = null;
      ws.onmessage = null;
      ws.onclose = null;
      ws.onerror = null;
      ws.close();
    } catch (err) {
      // 已关闭或从未连上，忽略。
    }
  }

  function scheduleReconnect(reason, hint) {
    if (state.fatal) return;
    clearTimeout(state.reconnect.timer);
    var attempt = state.reconnect.attempt + 1;
    state.reconnect.attempt = attempt;
    var delay = Math.min(RECONNECT_MAX_MS, Math.round(1000 * Math.pow(1.7, attempt - 1)));
    var detail = (reason ? reason + ' · ' : '') + '第 ' + attempt + ' 次重试，' + (delay / 1000).toFixed(1) + ' 秒后';
    if (hint) detail += ' · ' + hint;
    setWaiting('连接已断开，正在重连…', detail);
    state.reconnect.timer = setTimeout(function () {
      if (state.fatal) return;
      connectSignaling();
    }, delay);
  }

  function manualReconnect() {
    state.fatal = false;
    state.reconnect.attempt = 0;
    state.connectFailures = 0;
    state.readyReceived = false;
    clearTimeout(state.reconnect.timer);
    closeSignaling();
    closePeer();
    showOverlay('正在重建连接…', '重新连接信令并等待云端实例。', true, false, false);
    connectSignaling();
  }

  function sendJson(obj) {
    if (!state.ws || !state.wsOpen) return false;
    try {
      state.ws.send(JSON.stringify(obj));
      return true;
    } catch (err) {
      return false;
    }
  }

  function handleSignalText(raw) {
    var msg;
    try {
      msg = JSON.parse(raw);
    } catch (err) {
      console.warn('[player] 无法解析信令消息', raw);
      return;
    }
    if (!msg || !msg.type) return;
    switch (msg.type) {
      case 'ready':
        onReady(msg);
        break;
      case 'peer-joined':
        onPeerJoined(msg);
        break;
      case 'peer-left':
        onPeerLeft(msg);
        break;
      case 'stream-info':
        onStreamInfo(msg);
        break;
      case 'offer':
        onOffer(msg);
        break;
      case 'answer':
        onAnswer(msg);
        break;
      case 'ice':
        onRemoteIce(msg);
        break;
      case 'stats':
        onAgentStats(msg);
        break;
      case 'ping':
        sendJson({ type: 'pong', t: msg.t });
        break;
      case 'pong':
        onPong(msg);
        break;
      case 'error':
        onServerError(msg);
        break;
      case 'bye':
        onPeerBye(msg);
        break;
      default:
        break;
    }
  }

  function onReady(msg) {
    state.readyReceived = true;
    state.connectFailures = 0;
    if (Array.isArray(msg.iceServers)) state.iceServers = msg.iceServers;
    state.agentOnline = typeof msg.peerCount === 'number' ? msg.peerCount > 1 : state.agentOnline;
    if (!state.agentOnline) {
      setWaiting('等待云端实例', '信令已连接，agent 尚未加入，请稍候…');
    } else if (!state.mediaFlowing) {
      setWaiting('正在协商媒体', '云端实例已在线，等待 SDP / ICE 协商…');
    }
    renderPanel();
  }

  function onPeerJoined(msg) {
    if (msg.role && msg.role !== 'agent') return;
    state.agentOnline = true;
    setWaiting('云端实例已加入', '正在等待 offer 并协商媒体…');
    notifyEvent('peer-joined', 'agent');
    renderPanel();
  }

  function onPeerLeft(msg) {
    if (msg.role && msg.role !== 'agent') return;
    state.agentOnline = false;
    closePeer();
    setWaiting('云端实例已断开', 'agent 已离线，等待其重新连接…');
    toast('云端实例已断开', 'warn');
    notifyEvent('peer-left', 'agent');
    renderPanel();
  }

  function onPeerBye(msg) {
    state.agentOnline = false;
    closePeer();
    state.mediaFlowing = false;
    showOverlay('会话已结束', '云端实例已主动结束本次串流。', false, true, false);
    toast('云端实例结束了会话' + (msg.reason ? '：' + msg.reason : ''), 'info');
    notifyEvent('bye', msg.reason || '');
    renderPanel();
  }

  function onStreamInfo(msg) {
    state.streamInfo = msg;
    if (typeof msg.width === 'number' && msg.width > 0) state.stats.width = msg.width;
    if (typeof msg.height === 'number' && msg.height > 0) state.stats.height = msg.height;
    renderHud();
    renderPanel();
  }

  function onAgentStats(msg) {
    state.agentStats = msg;
    if (!ui.panel.hidden) renderPanel();
  }

  function onPong(msg) {
    var sentAt = typeof msg.t === 'number' ? msg.t : state.lastPingAt;
    if (sentAt) state.wsRttMs = Math.max(0, performance.now() - sentAt);
    renderPanel();
  }

  function onServerError(msg) {
    var code = msg.code || 'error';
    var message = msg.message || msg.msg || '未知错误';
    if (code === 'token_invalid' || code === 'token_expired' || code === 'session_mismatch' ||
        code === 'role_mismatch' || code === 'hello_invalid') {
      failFatal('信令鉴权失败', message);
      return;
    }
    toast('信令错误：' + message, 'error');
    notifyEvent('error', message);
  }

  // ==================== WebRTC ====================

  function ensurePeer() {
    if (state.pc) return state.pc;
    var pc = new RTCPeerConnection({
      iceServers: normalizeIceServers(state.iceServers),
      bundlePolicy: 'max-bundle'
    });
    state.pc = pc;
    state.pcState = pc.connectionState || 'new';
    state.iceState = pc.iceConnectionState || 'new';

    pc.onicecandidate = function (event) {
      if (!event.candidate) return;
      sendJson({
        type: 'ice',
        candidate: {
          candidate: event.candidate.candidate,
          sdpMid: event.candidate.sdpMid,
          sdpMLineIndex: event.candidate.sdpMLineIndex,
          usernameFragment: event.candidate.usernameFragment
        }
      });
    };

    pc.ontrack = function (event) {
      var stream = event.streams && event.streams[0] ? event.streams[0] : null;
      if (!stream) {
        if (!state.remoteStream) state.remoteStream = new MediaStream();
        state.remoteStream.addTrack(event.track);
        stream = state.remoteStream;
      }
      if (ui.video.srcObject !== stream) ui.video.srcObject = stream;
      tryPlayVideo();
      if (event.track.kind === 'video') {
        event.track.onunmute = function () { tryPlayVideo(); };
        watchFirstFrame();
      }
      renderPanel();
    };

    // M120 agent 是 offerer 且由它创建 input / input-fast 两条 DataChannel，
    // 播放端只通过 ondatachannel 接收，不主动 createDataChannel（除非 ?dc=negotiated）。
    pc.ondatachannel = function (event) {
      bindDataChannel(event.channel);
    };

    pc.onconnectionstatechange = function () {
      onPeerState('connection', pc.connectionState);
    };
    pc.oniceconnectionstatechange = function () {
      onPeerState('ice', pc.iceConnectionState);
    };
    pc.onsignalingstatechange = function () {
      renderPanel();
    };

    return pc;
  }

  function normalizeIceServers(servers) {
    var out = [];
    if (!Array.isArray(servers)) return out;
    servers.forEach(function (item) {
      if (!item) return;
      var urls = item.urls || item.url;
      if (!urls) return;
      var entry = { urls: urls };
      if (item.username) entry.username = item.username;
      if (item.credential) entry.credential = item.credential;
      out.push(entry);
    });
    return out;
  }

  function onPeerState(kind, value) {
    if (kind === 'connection') state.pcState = value;
    else state.iceState = value;
    renderPanel();

    if (kind !== 'connection') return;
    if (value === 'connected') {
      state.reconnect.attempt = 0;
      setWaiting('正在等待画面', '媒体通道已建立，等待首帧解码…');
      watchFirstFrame();
      requestKeyframe(true);
    } else if (value === 'failed') {
      closePeer();
      showOverlay('媒体连接失败', '已关闭媒体通道，等待 agent 重新发起协商。', false, true, true);
      toast('媒体连接失败', 'error');
      notifyEvent('error', '媒体连接失败');
    } else if (value === 'disconnected') {
      toast('媒体连接抖动，正在尝试恢复…', 'warn');
    }
  }

  function tryPlayVideo() {
    var promise = ui.video.play();
    if (promise && typeof promise.catch === 'function') {
      promise.catch(function () {
        // 自动播放被浏览器拦截时，等用户第一次点击画面（unlockAudio）再播。
      });
    }
  }

  function watchFirstFrame() {
    if (state.mediaFlowing) return;
    if (typeof ui.video.requestVideoFrameCallback !== 'function') return;
    frameToken += 1;
    var token = frameToken;
    ui.video.requestVideoFrameCallback(function () {
      if (token !== frameToken) return;
      onFirstFrame();
    });
  }

  function onFirstFrame() {
    if (state.mediaFlowing) return;
    state.mediaFlowing = true;
    hideOverlay();
    updatePointerHint();
    requestKeyframe(true);
    notifyEvent('first-frame', '');
    renderPanel();
  }

  function sdpOf(msg) {
    if (typeof msg.sdp === 'string' && msg.sdp) return msg.sdp;
    if (msg.description && typeof msg.description.sdp === 'string') return msg.description.sdp;
    if (msg.data && typeof msg.data.sdp === 'string') return msg.data.sdp;
    return '';
  }

  function extractFingerprint(sdp) {
    var mark = sdp.indexOf('a=fingerprint:');
    if (mark < 0) return '';
    var rest = sdp.slice(mark + 'a=fingerprint:'.length);
    var cr = String.fromCharCode(13);
    var lf = String.fromCharCode(10);
    var end = rest.length;
    var index = rest.indexOf(cr);
    if (index >= 0 && index < end) end = index;
    index = rest.indexOf(lf);
    if (index >= 0 && index < end) end = index;
    return rest.slice(0, end).trim();
  }

  function onOffer(msg) {
    var sdp = sdpOf(msg);
    if (!sdp) {
      toast('收到空的 offer，已忽略', 'error');
      return;
    }
    state.offerSeq += 1;
    var seq = state.offerSeq;
    // agent 重启后会新建 PeerConnection，DTLS 指纹变化必须本地重建，否则协商必然失败。
    var fingerprint = extractFingerprint(sdp);
    if (state.pc && state.remoteFingerprint && fingerprint && fingerprint !== state.remoteFingerprint) {
      closePeer();
    }
    state.remoteFingerprint = fingerprint;
    var pc = ensurePeer();

    (async function () {
      try {
        await waitForStable(pc, 3000);
        // 期间又来了新 offer，或者对端指纹变化导致 PC 被重建：这次协商直接放弃。
        if (seq !== state.offerSeq || state.pc !== pc) return;
        await pc.setRemoteDescription({ type: 'offer', sdp: sdp });
        if (seq !== state.offerSeq || state.pc !== pc) return;
        flushPendingIce(pc);
        // negotiated 模式必须在 createAnswer 之前建好 DataChannel，
        // 否则 answer 不会包含 application m-line，SCTP 无法建立。
        if (state.cfg.dc === 'negotiated') ensureNegotiatedChannels(pc);
        var answer = await pc.createAnswer();
        if (seq !== state.offerSeq || state.pc !== pc) return;
        await pc.setLocalDescription(answer);
        if (seq !== state.offerSeq || state.pc !== pc) return;
        sendJson({ type: 'answer', sdp: pc.localDescription.sdp });
        requestKeyframe(true);
      } catch (err) {
        console.error('[player] 处理 offer 失败', err);
        toast('媒体协商失败：' + describeError(err), 'error');
      }
    })();
  }

  async function onAnswer(msg) {
    var sdp = sdpOf(msg);
    if (!sdp || !state.pc) return;
    try {
      if (state.pc.signalingState === 'have-local-offer') {
        await state.pc.setRemoteDescription({ type: 'answer', sdp: sdp });
      }
    } catch (err) {
      toast('处理 answer 失败：' + describeError(err), 'error');
    }
  }

  function waitForStable(pc, timeoutMs) {
    return new Promise(function (resolve) {
      if (pc.signalingState === 'stable' || pc.signalingState === 'closed') {
        resolve();
        return;
      }
      var startedAt = Date.now();
      var timer = setInterval(function () {
        if (pc.signalingState === 'stable' || pc.signalingState === 'closed' || Date.now() - startedAt > timeoutMs) {
          clearInterval(timer);
          resolve();
        }
      }, 60);
    });
  }

  function normalizeCandidate(msg) {
    var raw = msg.candidate;
    if (typeof raw === 'string') {
      if (!raw) return null;
      return { candidate: raw, sdpMid: msg.sdpMid, sdpMLineIndex: msg.sdpMLineIndex };
    }
    if (raw && typeof raw === 'object') {
      if (!raw.candidate) return null;
      return {
        candidate: raw.candidate,
        sdpMid: raw.sdpMid,
        sdpMLineIndex: raw.sdpMLineIndex,
        usernameFragment: raw.usernameFragment
      };
    }
    return null;
  }

  function onRemoteIce(msg) {
    var candidate = normalizeCandidate(msg);
    if (!candidate) return;
    var pc = state.pc;
    if (!pc || !pc.remoteDescription) {
      state.pendingIce.push(candidate);
      return;
    }
    pc.addIceCandidate(candidate).catch(function (err) {
      console.warn('[player] 添加 ICE 候选失败', err);
    });
  }

  function flushPendingIce(pc) {
    if (!pc || !pc.remoteDescription) return;
    while (state.pendingIce.length > 0) {
      var candidate = state.pendingIce.shift();
      pc.addIceCandidate(candidate).catch(function (err) {
        console.warn('[player] 添加缓存 ICE 候选失败', err);
      });
    }
  }

  function ensureNegotiatedChannels(pc) {
    if (state.channels.input || !pc) return;
    try {
      // 与 agent 约定：input 可靠有序（id 0），input-fast 不可靠（id 2）。
      var reliable = pc.createDataChannel('input', { negotiated: true, id: 0, ordered: true });
      bindDataChannel(reliable);
      var fast = pc.createDataChannel('input-fast', {
        negotiated: true,
        id: 2,
        ordered: false,
        maxRetransmits: 0
      });
      bindDataChannel(fast);
      toast('已启用协商式输入通道', 'info');
    } catch (err) {
      toast('创建 DataChannel 失败：' + describeError(err), 'error');
    }
  }

  function closePeer() {
    var pc = state.pc;
    state.pc = null;
    state.pcState = 'new';
    state.iceState = 'new';
    state.remoteFingerprint = '';
    state.pendingIce.length = 0;
    state.channels.input = null;
    state.channels.fast = null;
    state.remoteStream = null;
    state.agentStats = null;
    state.mediaFlowing = false;
    frameToken += 1;
    resetStats();
    if (pc) {
      try {
        pc.onicecandidate = null;
        pc.ontrack = null;
        pc.ondatachannel = null;
        pc.onconnectionstatechange = null;
        pc.oniceconnectionstatechange = null;
        pc.onsignalingstatechange = null;
        pc.close();
      } catch (err) {
        // 已关闭，忽略。
      }
    }
    if (ui.video) {
      try { ui.video.srcObject = null; } catch (err) { /* 忽略 */ }
    }
    updatePointerHint();
    notifyEvent('closed', '');
    renderPanel();
  }

  function describeError(err) {
    if (!err) return '未知错误';
    return err.message || String(err);
  }

  // ==================== DataChannel / 输入 ====================

  function bindDataChannel(channel) {
    if (!channel) return;
    var label = channel.label || '';
    var isFast = label.indexOf('fast') >= 0;
    if (label.indexOf('input') !== 0 && !isFast) {
      console.warn('[player] 忽略非输入 DataChannel: ' + label);
      return;
    }
    channel.binaryType = 'arraybuffer';
    if (isFast) state.channels.fast = channel;
    else state.channels.input = channel;

    channel.onopen = function () {
      toast('输入通道 ' + label + ' 已就绪', 'ok');
      renderPanel();
    };
    channel.onclose = function () {
      if (state.channels.input === channel) state.channels.input = null;
      if (state.channels.fast === channel) state.channels.fast = null;
      renderPanel();
    };
    channel.onerror = function (event) {
      console.warn('[player] DataChannel 错误', label, event);
    };
    renderPanel();
  }

  function laneChannel(lane) {
    var channel = lane === 'fast' ? state.channels.fast : state.channels.input;
    if (channel && channel.readyState === 'open') return channel;
    return null;
  }

  function sendInput(buffer, lane) {
    if (state.fatal) return false;
    if (state.cfg.input !== 'ws') {
      // 可靠通道不回退到不可靠通道，避免按键/鼠标键被丢弃；反过来允许 fast 回退到可靠通道。
      var channel = laneChannel(lane);
      if (!channel && lane === 'fast') channel = laneChannel('reliable');
      if (channel) {
        try {
          channel.send(buffer);
          return true;
        } catch (err) {
          console.warn('[player] DataChannel 发送失败', err);
        }
      }
    }
    // 回退：协议第 5 节允许 player 通过 WS 二进制帧发送输入，signaling 原样转发。
    if (state.cfg.input !== 'datachannel' && state.wsOpen && state.ws) {
      try {
        state.ws.send(buffer);
        return true;
      } catch (err) {
        console.warn('[player] WebSocket 发送输入失败', err);
      }
    }
    return false;
  }

  function buildInputEvent(type, flags, code, x, y, wheel) {
    var buffer = new ArrayBuffer(INPUT_SIZE);
    var view = new DataView(buffer);
    view.setUint8(0, type);
    view.setUint8(1, 0);
    view.setUint16(2, flags, true);
    view.setUint16(4, code, true);
    view.setInt32(6, x, true);
    view.setInt32(10, y, true);
    view.setInt32(14, wheel, true);
    state.seq = (state.seq + 1) >>> 0;
    view.setUint32(18, state.seq, true);
    return buffer;
  }

  function isUiTarget(target) {
    return !!(target && target.closest && target.closest('.ui'));
  }

  function onKeyDown(event) {
    if (isUiTarget(event.target)) return;
    if (event.key === 'F1') {
      event.preventDefault();
      togglePanel();
      return;
    }
    if (event.key === 'F11') {
      event.preventDefault();
      toggleFullscreen();
      return;
    }
    if (event.key === 'Escape') {
      // Esc 只用于让浏览器释放指针锁定（浏览器默认行为），不关闭播放器、不转发。
      if (!state.pointerLocked) forwardKey(event, INPUT_FLAG.down);
      return;
    }
    if (event.key === 'F5' || event.key === 'F12') return;
    if (event.metaKey) return;
    if (forwardKey(event, INPUT_FLAG.down)) event.preventDefault();
  }

  function onKeyUp(event) {
    if (isUiTarget(event.target)) return;
    if (event.key === 'F1' || event.key === 'F11') return;
    if (event.metaKey) return;
    if (event.key === 'Escape') {
      // 按下时若处于指针锁定（未转发），抬起也不能转发，避免 agent 收到孤立 keyup。
      if (!state.pressedKeys[27]) return;
      forwardKey(event, INPUT_FLAG.up);
      return;
    }
    var code = vkOf(event);
    if (!code || !state.pressedKeys[code]) return;
    if (forwardKey(event, INPUT_FLAG.up)) event.preventDefault();
  }

  function forwardKey(event, flag) {
    if (flag === INPUT_FLAG.down) unlockAudio();
    var code = vkOf(event);
    if (!code || code === 229) return false;
    if (flag === INPUT_FLAG.down) state.pressedKeys[code] = true;
    else delete state.pressedKeys[code];
    return sendInput(buildInputEvent(INPUT_TYPE.key, flag, code, 0, 0, 0), 'reliable');
  }

  // 浏览器 KeyboardEvent.keyCode 基本等同 Windows VK；缺失时按 key 兜底。
  function vkOf(event) {
    var legacy = event.keyCode || 0;
    if (legacy > 0) return legacy;
    var key = event.key || '';
    if (key.length === 1) {
      var upper = key.toUpperCase();
      if (upper >= 'A' && upper <= 'Z') return upper.charCodeAt(0);
      if (key >= '0' && key <= '9') return key.charCodeAt(0);
    }
    var fallback = {
      Enter: 13,
      Tab: 9,
      Space: 32,
      Backspace: 8,
      Escape: 27,
      ArrowLeft: 37,
      ArrowUp: 38,
      ArrowRight: 39,
      ArrowDown: 40,
      Shift: 16,
      Control: 17,
      Alt: 18,
      Meta: 91,
      CapsLock: 20,
      Insert: 45,
      Delete: 46,
      Home: 36,
      End: 35,
      PageUp: 33,
      PageDown: 34,
      Pause: 19
    };
    return fallback[key] || 0;
  }

  function onMouseDown(event) {
    if (isUiTarget(event.target)) return;
    if (!isMediaReady()) return;
    unlockAudio();
    focusStage();
    // 只有媒体真正连上后才锁定指针，避免黑屏时把鼠标困在画面里。
    if (event.button === 0 && !state.pointerLocked && state.pcState === 'connected') requestPointerLock();
    state.pressedButtons[event.button] = true;
    sendMouseButton(event.button, INPUT_FLAG.down);
    event.preventDefault();
  }

  function onWindowMouseUp(event) {
    if (!state.pressedButtons[event.button]) return;
    delete state.pressedButtons[event.button];
    sendMouseButton(event.button, INPUT_FLAG.up);
  }

  function onWindowBlur() {
    releaseKeys();
    releaseMouseButtons();
    if (state.stageFocused) onStageBlur();
  }

  // 窗口失焦/切到工具栏时补发按键抬起，避免远端认为按键一直按着（例如按住 W 切窗）。
  function releaseKeys() {
    Object.keys(state.pressedKeys).forEach(function (key) {
      delete state.pressedKeys[key];
      sendInput(buildInputEvent(INPUT_TYPE.key, INPUT_FLAG.up, Number(key), 0, 0, 0), 'reliable');
    });
  }

  function releaseMouseButtons() {
    Object.keys(state.pressedButtons).forEach(function (key) {
      delete state.pressedButtons[key];
      sendMouseButton(Number(key), INPUT_FLAG.up);
    });
  }

  function sendMouseButton(domButton, flag) {
    var code = MOUSE_CODE[domButton];
    if (code === undefined) return;
    sendInput(buildInputEvent(INPUT_TYPE.mouseButton, flag, code, 0, 0, 0), 'reliable');
  }

  function onMouseMove(event) {
    if (state.pcState !== 'connected') return;
    if (!state.pointerLocked && isUiTarget(event.target)) return;
    if (state.pointerLocked) {
      var dx = Math.round(event.movementX || 0);
      var dy = Math.round(event.movementY || 0);
      if (dx !== 0 || dy !== 0) scheduleMove(dx, dy, true);
    } else {
      var pos = normalizeCoords(event.clientX, event.clientY);
      scheduleMove(pos[0], pos[1], false);
    }
  }

  function scheduleMove(x, y, relative) {
    state.pendingMove = { x: x, y: y, relative: relative };
    if (state.moveScheduled) return;
    state.moveScheduled = true;
    requestAnimationFrame(function () {
      state.moveScheduled = false;
      var move = state.pendingMove;
      state.pendingMove = null;
      if (!move) return;
      var flags = move.relative ? INPUT_FLAG.relative : 0;
      sendInput(buildInputEvent(INPUT_TYPE.mouseMove, flags, 0, move.x, move.y, 0), 'fast');
    });
  }

  // 视频以 object-fit: contain 显示，按实际渲染区域把坐标映射到 0..65535。
  function normalizeCoords(clientX, clientY) {
    var rect = ui.video.getBoundingClientRect();
    var videoWidth = ui.video.videoWidth || (state.streamInfo && state.streamInfo.width) || 1920;
    var videoHeight = ui.video.videoHeight || (state.streamInfo && state.streamInfo.height) || 1080;
    var scale = Math.min(rect.width / videoWidth, rect.height / videoHeight);
    var drawWidth = videoWidth * scale;
    var drawHeight = videoHeight * scale;
    if (!drawWidth || !drawHeight) return [0, 0];
    var left = rect.left + (rect.width - drawWidth) / 2;
    var top = rect.top + (rect.height - drawHeight) / 2;
    var nx = (clientX - left) / drawWidth;
    var ny = (clientY - top) / drawHeight;
    nx = Math.min(1, Math.max(0, nx));
    ny = Math.min(1, Math.max(0, ny));
    return [Math.round(nx * 65535), Math.round(ny * 65535)];
  }

  function onWheel(event) {
    if (isUiTarget(event.target)) return;
    if (state.pcState !== 'connected') return;
    event.preventDefault();
    var notches = Math.round(Math.abs(event.deltaY) / 100);
    if (notches < 1) notches = 1;
    if (notches > 10) notches = 10;
    var wheel = (event.deltaY < 0 ? 120 : -120) * notches;
    var pos = state.pointerLocked ? [32767, 32767] : normalizeCoords(event.clientX, event.clientY);
    sendInput(buildInputEvent(INPUT_TYPE.mouseWheel, 0, 0, pos[0], pos[1], wheel), 'reliable');
  }

  function requestPointerLock() {
    if (typeof ui.stage.requestPointerLock !== 'function') return;
    try {
      var promise = ui.stage.requestPointerLock();
      if (promise && typeof promise.catch === 'function') {
        promise.catch(function (err) {
          console.warn('[player] 指针锁定失败', err);
        });
      }
    } catch (err) {
      // 浏览器拒绝时保持绝对坐标模式。
    }
  }

  function onPointerLockChange() {
    state.pointerLocked = document.pointerLockElement === ui.stage;
    updatePointerHint();
    renderPanel();
  }

  function onStageFocus() {
    state.stageFocused = true;
    if (isMediaReady()) {
      sendInput(buildInputEvent(INPUT_TYPE.focus, INPUT_FLAG.down, 0, 0, 0, 0), 'reliable');
    }
  }

  function onStageBlur() {
    if (!state.stageFocused) return;
    state.stageFocused = false;
    releaseKeys();
    releaseMouseButtons();
    sendInput(buildInputEvent(INPUT_TYPE.focus, INPUT_FLAG.up, 0, 0, 0, 0), 'reliable');
  }

  function isMediaReady() {
    return state.wsOpen || state.pcState === 'connected';
  }

  function unlockAudio() {
    if (!state.muted || state.userMuted) return;
    state.muted = false;
    ui.video.muted = false;
    updateSoundButton();
    tryPlayVideo();
  }

  function toggleSound() {
    state.muted = !state.muted;
    state.userMuted = state.muted;
    ui.video.muted = state.muted;
    updateSoundButton();
    if (!state.muted) tryPlayVideo();
  }

  function updateSoundButton() {
    if (!ui.btnSound) return;
    ui.btnSound.textContent = state.muted ? '🔇 已静音' : '🔊 声音';
  }

  // ==================== 全屏 / 面板 ====================

  function toggleFullscreen() {
    if (!document.fullscreenElement) {
      var enter = ui.stage.requestFullscreen ? ui.stage.requestFullscreen() : null;
      if (enter && typeof enter.catch === 'function') {
        enter.catch(function (err) {
          toast('进入全屏失败：' + describeError(err), 'error');
        });
      }
    } else {
      var exit = document.exitFullscreen ? document.exitFullscreen() : null;
      if (exit && typeof exit.catch === 'function') exit.catch(function () {});
    }
  }

  function onFullscreenChange() {
    var fullscreen = document.fullscreenElement === ui.stage;
    if (ui.btnFullscreen) {
      ui.btnFullscreen.textContent = fullscreen ? '⛶ 退出全屏' : '⛶ 全屏';
    }
  }

  function updateFullscreenButton() {
    if (!ui.btnFullscreen) return;
    ui.btnFullscreen.textContent = document.fullscreenElement ? '⛶ 退出全屏' : '⛶ 全屏';
  }

  function togglePanel() {
    if (!ui.panel) return;
    ui.panel.hidden = !ui.panel.hidden;
    if (!ui.panel.hidden) renderPanel();
  }

  // ==================== 统计 ====================

  function startRenderLoop() {
    if (state.timers.render) clearInterval(state.timers.render);
    state.timers.render = setInterval(function () {
      renderHud();
      if (!ui.panel.hidden) renderPanel();
    }, 300);
  }

  function startStatsLoop() {
    stopStatsLoop();
    state.timers.stats = setInterval(function () {
      if (!state.pc) return;
      collectStats().then(function () {
        renderHud();
        if (!ui.panel.hidden) renderPanel();
        publishStats();
      });
    }, STATS_INTERVAL_MS);
  }

  function stopStatsLoop() {
    if (state.timers.stats) {
      clearInterval(state.timers.stats);
      state.timers.stats = 0;
    }
  }

  function collectStats() {
    var pc = state.pc;
    if (!pc) return Promise.resolve();
    return pc.getStats().then(function (report) {
      var now = performance.now();
      var inbound = null;
      var pair = null;
      report.forEach(function (item) {
        if (item.type === 'inbound-rtp' && (item.kind === 'video' || item.mediaType === 'video')) {
          inbound = item;
        }
        if (item.type === 'candidate-pair' && item.state === 'succeeded') {
          if (!pair || item.nominated === true) pair = item;
        }
      });

      var elapsed = state.prev.at > 0 ? (now - state.prev.at) / 1000 : 0;
      if (inbound) {
        var bytes = Number(inbound.bytesReceived || 0);
        if (elapsed > 0 && state.prev.bytes > 0 && bytes >= state.prev.bytes) {
          state.stats.bitrateKbps = ((bytes - state.prev.bytes) * 8) / elapsed / 1000;
        }
        state.prev.bytes = bytes;

        if (typeof inbound.framesPerSecond === 'number' && inbound.framesPerSecond > 0) {
          state.stats.fps = inbound.framesPerSecond;
        } else if (typeof inbound.framesDecoded === 'number' && elapsed > 0) {
          var frames = inbound.framesDecoded;
          if (state.prev.frames > 0) state.stats.fps = (frames - state.prev.frames) / elapsed;
          state.prev.frames = frames;
        }

        var lost = Number(inbound.packetsLost || 0);
        var received = Number(inbound.packetsReceived || 0);
        state.stats.packetsLost = lost > 0 ? lost : 0;
        state.stats.packetLoss = lost > 0 && lost + received > 0 ? (lost / (lost + received)) * 100 : 0;
        state.stats.jitterMs = Number(inbound.jitter || 0) * 1000;
        if (inbound.frameWidth) state.stats.width = inbound.frameWidth;
        if (inbound.frameHeight) state.stats.height = inbound.frameHeight;
      }

      if (pair && typeof pair.currentRoundTripTime === 'number') {
        state.stats.rttMs = pair.currentRoundTripTime * 1000;
      }
      state.prev.at = now;

      // 丢包超过 5% 时请求关键帧（协议要求 1 秒内最多一次）。
      if (state.stats.packetLoss > 5) requestKeyframe(false);
    }).catch(function (err) {
      console.warn('[player] 读取 getStats 失败', err);
    });
  }

  function resetStats() {
    state.stats = {
      fps: 0,
      bitrateKbps: 0,
      rttMs: 0,
      jitterMs: 0,
      packetLoss: 0,
      packetsLost: 0,
      width: 0,
      height: 0
    };
    state.prev = { bytes: 0, frames: 0, at: 0 };
    renderHud();
  }

  function publishStats() {
    var stats = state.stats;
    var payload = {
      fps: round1(stats.fps),
      bitrateKbps: Math.round(stats.bitrateKbps),
      rttMs: round1(stats.rttMs || state.wsRttMs),
      jitterMs: round1(stats.jitterMs),
      packetLoss: round2(stats.packetLoss),
      packetsLost: stats.packetsLost,
      width: stats.width,
      height: stats.height
    };
    sendJson({
      type: 'stats',
      side: 'player',
      fps: payload.fps,
      bitrateKbps: payload.bitrateKbps,
      rttMs: payload.rttMs,
      jitterMs: payload.jitterMs,
      packetsLost: payload.packetsLost,
      recvFps: Math.round(stats.fps)
    });
    notifyNative('stats', payload);
  }

  function requestKeyframe(force) {
    var now = Date.now();
    if (!force && now - state.lastKeyframeAt < KEYFRAME_INTERVAL_MS) return;
    state.lastKeyframeAt = now;
    sendJson({ type: 'request-keyframe' });
  }

  function startPing() {
    stopPing();
    state.timers.ping = setInterval(function () {
      if (!state.wsOpen) return;
      state.lastPingAt = performance.now();
      sendJson({ type: 'ping', t: Math.round(state.lastPingAt) });
    }, PING_INTERVAL_MS);
  }

  function stopPing() {
    if (state.timers.ping) {
      clearInterval(state.timers.ping);
      state.timers.ping = 0;
    }
  }

  function round1(value) {
    var number = Number(value);
    if (!isFinite(number)) return 0;
    return Math.round(number * 10) / 10;
  }

  function round2(value) {
    var number = Number(value);
    if (!isFinite(number)) return 0;
    return Math.round(number * 100) / 100;
  }

  function fmt1(value) {
    var number = Number(value);
    if (!isFinite(number) || number === 0) return '--';
    return String(Math.round(number * 10) / 10);
  }

  function formatBitrate(kbps) {
    var number = Number(kbps);
    if (!isFinite(number) || number < 1) return '--';
    if (number >= 1000) return (number / 1000).toFixed(1) + ' Mbps';
    return Math.round(number) + ' kbps';
  }

  function resolutionText() {
    var width = state.stats.width || (state.streamInfo && state.streamInfo.width) || 0;
    var height = state.stats.height || (state.streamInfo && state.streamInfo.height) || 0;
    return width && height ? width + '×' + height : '--';
  }

  function codecText() {
    var info = state.streamInfo;
    if (!info) return '--';
    var parts = [];
    if (info.codec) parts.push(String(info.codec));
    if (info.fps) parts.push(info.fps + ' fps');
    if (info.bitrateKbps) parts.push(formatBitrate(info.bitrateKbps));
    return parts.length > 0 ? parts.join(' · ') : '--';
  }

  function channelReady(channel) {
    return channel ? channel.readyState : '无';
  }

  function renderHud() {
    var stats = state.stats;
    setText(ui.hudFps, stats.fps > 0 ? String(Math.round(stats.fps)) : '--');
    setText(ui.hudBitrate, formatBitrate(stats.bitrateKbps));
    var rtt = stats.rttMs || state.wsRttMs;
    setText(ui.hudRtt, rtt > 0 ? Math.round(rtt) + ' ms' : '--');
    setText(ui.hudLoss, stats.packetLoss > 0 ? stats.packetLoss.toFixed(1) + '%' : '0.0%');
    setText(ui.hudRes, resolutionText());
  }

  function renderPanel() {
    if (!ui.panel || ui.panel.hidden || !ui.panelBody) return;
    var rows = buildPanelRows();
    var body = ui.panelBody;
    while (body.firstChild) body.removeChild(body.firstChild);
    rows.forEach(function (row) {
      var wrap = document.createElement('div');
      wrap.className = 'panel-row';
      var key = document.createElement('span');
      key.className = 'panel-key';
      key.textContent = row[0];
      var value = document.createElement('span');
      value.className = 'panel-value';
      value.textContent = row[1];
      wrap.appendChild(key);
      wrap.appendChild(value);
      body.appendChild(wrap);
    });
  }

  function buildPanelRows() {
    var stats = state.stats;
    var agent = state.agentStats || {};
    var rows = [];
    rows.push(['会话 ID', state.cfg ? state.cfg.sessionId : '-']);
    rows.push(['信令连接', state.wsOpen ? '已连接' : '未连接']);
    rows.push(['云端实例', state.agentOnline ? '在线' : '离线']);
    rows.push(['媒体连接', STATE_TEXT[state.pcState] || state.pcState]);
    rows.push(['ICE 状态', STATE_TEXT[state.iceState] || state.iceState]);
    rows.push(['输入通道', 'input ' + channelReady(state.channels.input) + ' / fast ' + channelReady(state.channels.fast)]);
    rows.push(['输入方式', state.cfg ? state.cfg.input : 'auto']);
    rows.push(['分辨率', resolutionText()]);
    rows.push(['编码', codecText()]);
    rows.push(['接收 FPS', fmt1(stats.fps)]);
    rows.push(['接收码率', formatBitrate(stats.bitrateKbps)]);
    rows.push(['媒体 RTT', stats.rttMs ? fmt1(stats.rttMs) + ' ms' : '--']);
    rows.push(['信令 RTT', state.wsRttMs ? fmt1(state.wsRttMs) + ' ms' : '--']);
    rows.push(['抖动', stats.jitterMs ? fmt1(stats.jitterMs) + ' ms' : '--']);
    rows.push(['丢包率', stats.packetLoss > 0 ? stats.packetLoss.toFixed(2) + '%' : '0.00%']);
    rows.push(['累计丢包', String(stats.packetsLost || 0)]);
    if (agent.encodeMs || agent.captureMs || agent.queueMs) {
      rows.push(['远端采集/编码', fmt1(agent.captureMs) + ' / ' + fmt1(agent.encodeMs) + ' ms']);
      rows.push(['远端队列', fmt1(agent.queueMs) + ' ms']);
    }
    if (agent.decodeMs || agent.renderMs) {
      rows.push(['解码/渲染', fmt1(agent.decodeMs) + ' / ' + fmt1(agent.renderMs) + ' ms']);
    }
    rows.push(['指针锁定', state.pointerLocked ? '已锁定' : '未锁定']);
    return rows;
  }

  // ==================== WKWebView 桥接（macOS 客户端可选） ====================

  function notifyNative(kind, payload) {
    try {
      var handlers = window.webkit && window.webkit.messageHandlers;
      if (!handlers) return;
      if (kind === 'stats' && handlers.cgStats) {
        handlers.cgStats.postMessage(payload);
      } else if (kind === 'event' && handlers.cgEvent) {
        handlers.cgEvent.postMessage(payload);
      }
    } catch (err) {
      // 普通浏览器或未注入桥接时忽略。
    }
  }

  function notifyEvent(name, message) {
    notifyNative('event', { event: name, message: message || '' });
  }

  // ==================== 入口 ====================

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', boot);
  } else {
    boot();
  }

  window.addEventListener('beforeunload', function () {
    stopPing();
    stopStatsLoop();
    closeSignaling();
  });
})();
