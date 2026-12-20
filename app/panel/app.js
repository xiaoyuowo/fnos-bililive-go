(function () {
  'use strict';

  var state = {
    info: {},
    lives: [],
    panel: {},
    storage: null,
    net: null,
    logFiles: [],
    activeTab: 'overview',
    entry: null,
    pkgVersion: ''
  };
  var toastTimer = null;
  var logTimer = null;
  var netTimer = null;
  var liveTimer = null;
  // 面板与 API 的网关前缀；用绝对路径，避免无尾斜杠地址下的相对路径解析错误
  var BASE = '/app/bililivegofnos/';
  // 直连入口在 fnConnect 下的三级域名前缀，对应 app/ui/config 的 bililivegofnos.direct
  var DIRECT_SUBDOMAIN = 'bililivegofnos-direct';
  // 探测三级域名是否可达的超时（毫秒）
  var PROBE_TIMEOUT = 6000;
  // 预设只覆盖本机与 192.168.0.0/16；10.0.0.0/8、172.16.0.0/12 由用户在自定义框里填写
  var LAN_PRESET = ['127.0.0.1/32', '192.168.0.0/16'];
  var ALL_PRESET = ['0.0.0.0/0'];

  function $(id) {
    return document.getElementById(id);
  }

  function esc(value) {
    return String(value === null || value === undefined ? '' : value)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function safeUrl(url) {
    return typeof url === 'string' && /^https?:\/\//i.test(url) ? url : '';
  }

  function formatBytes(bytes) {
    var n = Number(bytes) || 0;
    var units = ['B', 'KB', 'MB', 'GB', 'TB'];
    var i = 0;
    while (n >= 1024 && i < units.length - 1) {
      n = n / 1024;
      i += 1;
    }
    return (i === 0 ? String(n) : n.toFixed(1)) + ' ' + units[i];
  }

  function toast(message, isError) {
    var el = $('toast');
    el.textContent = message;
    el.className = 'toast' + (isError ? ' error' : '');
    el.hidden = false;
    if (toastTimer) {
      clearTimeout(toastTimer);
    }
    toastTimer = setTimeout(function () {
      el.hidden = true;
    }, 4000);
  }

  // 面板与 API 同处网关前缀下，统一使用相对路径
  async function request(url, options) {
    var opts = options || {};
    if (!opts.cache) {
      opts.cache = 'no-store';
    }
    var res = await fetch(url, opts);
    var text = await res.text();
    var data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (err) {
        data = null;
      }
    }
    if (!res.ok) {
      throw new Error((data && (data.err_msg || data.error)) || ('请求失败：HTTP ' + res.status));
    }
    if (data && data.error) {
      throw new Error(data.error);
    }
    return data;
  }

  // bililive-go 上游接口
  function api(path, options) {
    return request(BASE + 'api/' + path, options);
  }

  // 容器内管理后端
  function papi(path, options) {
    return request(BASE + 'panel-api/' + path, options);
  }

  function settings() {
    return (state.panel && state.panel.settings) || {};
  }

  function isLocalHost(host) {
    return /^\d{1,3}(\.\d{1,3}){3}$/.test(host) || host === 'localhost' || host.indexOf(':') >= 0;
  }

  // 当前是否通过域名访问（https、无端口、不是 IP/localhost）。
  // fnConnect 的基础域名不止一个，所以不维护域名白名单，改为实际探测三级域名是否可达。
  function onDomain() {
    var loc = window.location;
    if (loc.protocol !== 'https:' || loc.port || isLocalHost(loc.hostname)) {
      return false;
    }
    return loc.hostname.indexOf('.') > 0;
  }

  function directPort() {
    return state.panel.direct_port || (state.info && state.info.direct_port) || '';
  }

  // 内网入口：http://主机:端口/
  // 独立端口由容器内 nginx 提供，只监听明文 HTTP（不监听 TLS）。
  // fnOS 开启「强制 HTTPS」后，桌面与网关面板本身运行在 https 下，
  // 这里不能跟随 window.location.protocol，否则会给出 https://主机:端口 而打不开。
  function lanUrl() {
    var port = directPort();
    if (!port) {
      return '';
    }
    return 'http://' + window.location.hostname + ':' + port + '/';
  }

  // 远程入口候选：fnConnect 三级域名，端口不出现在地址里
  function remoteCandidate() {
    if (!onDomain()) {
      return '';
    }
    return 'https://' + DIRECT_SUBDOMAIN + '.' + window.location.hostname + '/';
  }

  // 探测候选地址是否可达：no-cors 请求只要能连上（401/403/跳转登录都算）就视为可达；
  // DNS 解析失败、证书错误、连接被拒会抛错，视为不可达。
  async function probeReachable(url) {
    if (!url || typeof AbortController === 'undefined') {
      return false;
    }
    var controller = new AbortController();
    var timer = setTimeout(function () {
      controller.abort();
    }, PROBE_TIMEOUT);
    try {
      await fetch(url, { method: 'GET', mode: 'no-cors', cache: 'no-store', signal: controller.signal });
      clearTimeout(timer);
      return true;
    } catch (err) {
      clearTimeout(timer);
      return false;
    }
  }

  // 「打开完整界面」只有一个入口：内网访问直接用主机:端口；
  // 域名访问先探测三级域名，可达就用远程入口，否则退回主机:端口并说明原因。
  async function resolveEntry() {
    if (!onDomain()) {
      return { kind: 'lan', url: lanUrl() };
    }
    var remote = remoteCandidate();
    if (await probeReachable(remote)) {
      return { kind: 'fnconnect', url: remote };
    }
    return { kind: 'other', url: lanUrl() };
  }

  // 面板显示的版本以应用包版本为准（version.json 由构建脚本按 manifest 生成），
  // 读不到时退回上游 /api/info 的镜像内版本
  async function loadVersion() {
    try {
      var data = await request(BASE + 'version.json');
      state.pkgVersion = (data && data.version) || '';
    } catch (err) {
      state.pkgVersion = '';
    }
  }

  function renderEntry() {
    var el = $('ov-open-full');
    var note = $('ov-conn-note');
    var entry = state.entry;
    if (!entry) {
      setEntry(el, '');
      if (note) {
        note.textContent = '正在检测可用的入口…';
      }
      return;
    }
    setEntry(el, entry.url);
    if (note && !entry.url) {
      note.textContent = '没有获取到独立端口，暂时给不出完整界面地址。';
      return;
    }
    if (note) {
      if (entry.kind === 'fnconnect') {
        note.textContent = '当前通过 fnConnect 远程访问，点击后打开远程入口。';
      } else if (entry.kind === 'lan') {
        note.textContent = '当前在局域网内访问，点击后打开内网入口。';
      } else {
        note.textContent = '当前域名下没有可用的远程入口，已改为按「主机:端口」打开；打不开时请改用内网地址或 fnConnect 域名访问本面板。';
      }
    }
  }

  function refreshEntry() {
    state.entry = null;
    renderEntry();
    resolveEntry().then(function (entry) {
      state.entry = entry;
      renderEntry();
    });
  }

  // 入口统一用按钮呈现：能给出地址才可点，否则禁用并说明原因
  function setEntry(el, url) {
    if (!el) {
      return;
    }
    if (url) {
      el.href = url;
      el.removeAttribute('aria-disabled');
      el.classList.remove('disabled');
    } else {
      el.removeAttribute('href');
      el.setAttribute('aria-disabled', 'true');
      el.classList.add('disabled');
    }
  }

  function bypassText(list) {
    if (!list || !list.length) {
      return '关闭（全部需要用户名和密码）';
    }
    return list.join('、');
  }

  // 容器网速：paneld 每秒采样一次，面板每 2 秒取一次并画最近 60 秒曲线
  function drawNetChart(points) {
    var svg = $('net-chart');
    if (!svg) {
      return;
    }
    if (!points || !points.length) {
      svg.innerHTML = '';
      return;
    }
    var W = 600;
    var H = 120;
    var pad = 6;
    var max = 0;
    var i;
    for (i = 0; i < points.length; i += 1) {
      max = Math.max(max, points[i].rx || 0, points[i].tx || 0);
    }
    // 空载时给一个下限，避免曲线被微小流量放大成锯齿
    var scaleMax = Math.max(max, 10 * 1024);
    var span = Math.max(points.length - 1, 1);

    function line(key) {
      var d = '';
      for (var j = 0; j < points.length; j += 1) {
        var x = pad + (W - pad * 2) * (j / span);
        var ratio = Math.min((points[j][key] || 0) / scaleMax, 1);
        var y = H - pad - (H - pad * 2) * ratio;
        d += (j === 0 ? 'M' : 'L') + x.toFixed(1) + ' ' + y.toFixed(1);
      }
      return d;
    }

    function area(key) {
      return line(key) + 'L' + (W - pad) + ' ' + (H - pad) + 'L' + pad + ' ' + (H - pad) + 'Z';
    }

    svg.innerHTML =
      '<path d="' + area('rx') + '" fill="rgba(34,197,94,0.14)" stroke="none"/>' +
      '<path d="' + area('tx') + '" fill="rgba(18,150,219,0.14)" stroke="none"/>' +
      '<path d="' + line('rx') + '" fill="none" stroke="#22c55e" stroke-width="2" vector-effect="non-scaling-stroke"/>' +
      '<path d="' + line('tx') + '" fill="none" stroke="#1296db" stroke-width="2" vector-effect="non-scaling-stroke"/>';

    var peak = $('net-peak');
    if (peak) {
      peak.textContent = '峰值 ' + formatBytes(max) + '/s';
    }
  }

  function renderNet() {
    var net = state.net;
    if (!net) {
      return;
    }
    $('net-rx').textContent = formatBytes(net.rx_bps);
    $('net-tx').textContent = formatBytes(net.tx_bps);
    $('net-rx-total').textContent = formatBytes(net.rx_total);
    $('net-tx-total').textContent = formatBytes(net.tx_total);
    // 不显示网卡名：容器里固定是 eth0，对使用者没有意义
    drawNetChart(net.history || []);
  }

  async function loadNet() {
    try {
      state.net = await papi('net');
      renderNet();
    } catch (err) {
      /* 网速读取失败不影响其它内容 */
    }
  }

  function startNetTimer() {
    if (netTimer) {
      return;
    }
    netTimer = setInterval(function () {
      if (state.activeTab === 'overview' && !document.hidden) {
        loadNet();
      }
    }, 2000);
  }

  // 直播间状态单独轮询：开播、开始录制、报错都要自己浮出来，不用手动刷新
  async function loadLives() {
    try {
      var lives = await api('lives');
      state.lives = Array.isArray(lives) ? lives : [];
      renderOverview();
      renderRooms();
    } catch (err) {
      /* 读取失败保持当前显示 */
    }
  }

  function startLiveTimer() {
    if (liveTimer) {
      return;
    }
    liveTimer = setInterval(function () {
      if ((state.activeTab === 'overview' || state.activeTab === 'rooms') && !document.hidden) {
        loadLives();
      }
    }, 5000);
  }
  // ---------- 运行状态：环形占比 + 正在录制的人 ----------
  function drawRing(parts, total) {
    var svg = $('ov-ring');
    if (!svg) {
      return;
    }
    var R = 46;
    var C = 2 * Math.PI * R;
    var html = '<circle cx="60" cy="60" r="' + R + '" fill="none" style="stroke:var(--line)" stroke-width="14"/>';
    if (total > 0) {
      var offset = 0;
      for (var i = 0; i < parts.length; i += 1) {
        var len = C * parts[i].value / total;
        if (len <= 0) {
          continue;
        }
        html += '<circle cx="60" cy="60" r="' + R + '" fill="none" style="stroke:' + parts[i].color + '" ' +
          'stroke-width="14" stroke-dasharray="' + len.toFixed(2) + ' ' + (C - len).toFixed(2) + '" ' +
          'stroke-dashoffset="' + (-offset).toFixed(2) + '" transform="rotate(-90 60 60)"/>';
        offset += len;
      }
    }
    html += '<text x="60" y="58" text-anchor="middle" class="ring-num">' + total + '</text>' +
      '<text x="60" y="76" text-anchor="middle" class="ring-label">直播间</text>';
    svg.innerHTML = html;
  }

  function roomTitle(live) {
    return live.host_name || live.room_name || '未命名直播间';
  }

  function recItem(live) {
    var url = safeUrl(live.live_url);
    var sub = [live.platform_cn_name, live.room_name].filter(function (v) { return !!v; }).join(' · ');
    return '<div class="rec-item">' +
      '<span class="rec-pulse"></span>' +
      '<div class="rec-main">' +
        '<div class="rec-host">' + esc(roomTitle(live)) + '</div>' +
        '<div class="rec-sub">' + esc(sub || '直播间') + '</div>' +
      '</div>' +
      (url ? '<a class="rec-open" href="' + esc(url) + '" target="_blank" rel="noreferrer">打开直播间</a>' : '') +
    '</div>';
  }

  function renderStatus() {
    var lives = state.lives || [];
    var recording = lives.filter(function (live) { return live.recording; });
    var waiting = lives.filter(function (live) { return live.listening && !live.recording; });
    var idle = lives.filter(function (live) { return !live.listening; });

    drawRing([
      { value: recording.length, color: '#ef4444' },
      { value: waiting.length, color: '#22c55e' },
      { value: idle.length, color: '#9ca3af' }
    ], lives.length);

    $('ov-leg-rec').textContent = String(recording.length);
    $('ov-leg-wait').textContent = String(waiting.length);
    $('ov-leg-idle').textContent = String(idle.length);

    var summary = $('ov-status-summary');
    if (summary) {
      if (recording.length) {
        summary.textContent = '正在录制 ' + recording.length + ' 个直播间';
      } else if (waiting.length) {
        summary.textContent = waiting.length + ' 个直播间在监听，等待开播';
      } else if (lives.length) {
        summary.textContent = '没有直播间在监听';
      } else {
        summary.textContent = '还没有添加直播间';
      }
    }

    var list = $('ov-rec-list');
    if (list) {
      list.innerHTML = recording.length
        ? recording.map(recItem).join('')
        : '<div class="rec-empty">当前没有正在录制的直播间</div>';
    }

    var waitList = $('ov-wait-list');
    if (waitList) {
      waitList.innerHTML = waiting.length
        ? waiting.map(function (live) {
            return '<span class="chip">' + esc(roomTitle(live)) +
              (live.platform_cn_name ? ' · ' + esc(live.platform_cn_name) : '') + '</span>';
          }).join('')
        : '<span class="hint">没有</span>';
    }
  }

  function renderOverview() {
    var lives = state.lives;
    var listening = lives.filter(function (live) { return live.listening; }).length;
    var recording = lives.filter(function (live) { return live.recording; }).length;
    var s = settings();
    var tc = state.panel.tc || {};

    $('ov-version').textContent = state.pkgVersion || state.info.app_version || '-';
    // 完整界面里的 bgo 版本：用户在上游界面自更新过时，这里显示的就是自更新后的版本
    var bgoVersion = (state.info && state.info.app_version) || '';
    $('ov-bgo-version').textContent = bgoVersion && bgoVersion !== state.pkgVersion ? '内核 ' + bgoVersion : '';
    $('ov-total').textContent = String(lives.length);
    $('ov-listening').textContent = String(listening);
    $('ov-recording').textContent = String(recording);

    renderEntry();
    renderStatus();

    if (!s.upload_limit_mbps || s.upload_limit_mbps === '0') {
      $('ov-limit').textContent = '未启用';
    } else {
      var text = s.upload_limit_mbps + ' Mbps';
      if (tc.ip_count) {
        text += '（已生效目标 ' + tc.ip_count + ' 个）';
      }
      $('ov-limit').textContent = text;
    }
    $('ov-bypass').textContent = bypassText(s.lan_bypass);

    var toolsReady = !!state.panel.btools_ready;
    $('ov-tools').textContent = toolsReady
      ? '正常（抖音等平台可用）'
      : '未就绪（抖音等依赖内置工具的平台暂时不可用）';
    var toolsDot = $('ov-tools-dot');
    if (toolsDot) {
      toolsDot.className = 'dot ' + (toolsReady ? 'ok' : 'bad');
    }

    var storage = state.storage;
    if (storage) {
      $('ov-files').textContent = String(storage.file_count || 0);
      $('ov-free').textContent = formatBytes(storage.fs_free);
      var recent = storage.recent || [];
      $('ov-recent').innerHTML = recent.length
        ? recent.map(function (f) {
            return '<tr><td>' + esc(f.path) + '</td><td>' + formatBytes(f.size) + '</td><td>' + esc(f.modified) + '</td></tr>';
          }).join('')
        : '<tr><td colspan="3" class="empty">还没有录制文件</td></tr>';
    } else {
      $('ov-files').textContent = '-';
      $('ov-free').textContent = '-';
      $('ov-recent').innerHTML = '<tr><td colspan="3" class="empty">未读取</td></tr>';
    }
  }

  function statusText(live) {
    var parts = [live.status ? '直播中' : '未开播'];
    parts.push(live.listening ? '监听中' : '未监听');
    if (live.recording) {
      parts.push('录制中');
    } else if (live.recording_preparing) {
      parts.push('录制准备中');
    }
    if (live.initializing) {
      parts.push('初始化中');
    }
    return parts.join(' · ');
  }

  function renderRooms() {
    var body = $('rooms-body');
    if (!state.lives.length) {
      body.innerHTML = '<tr><td colspan="5" class="empty">还没有直播间</td></tr>';
      return;
    }
    body.innerHTML = state.lives.map(function (live) {
      var action = live.listening ? 'stop' : 'start';
      var actionText = live.listening ? '停止监听' : '开始监听';
      var url = safeUrl(live.live_url);
      var room = esc(live.room_name || live.live_url || '-');
      var roomCell = url
        ? '<a href="' + esc(url) + '" target="_blank" rel="noreferrer">' + room + '</a>'
        : room;
      var error = live.last_error ? '<div class="err">' + esc(live.last_error) + '</div>' : '';
      return '<tr>' +
        '<td>' + esc(live.platform_cn_name || '-') + '</td>' +
        '<td>' + esc(live.host_name || '-') + '</td>' +
        '<td>' + roomCell + '</td>' +
        '<td>' + esc(statusText(live)) + error + '</td>' +
        '<td class="actions">' +
          '<button type="button" data-action="' + action + '" data-id="' + esc(live.id) + '">' + actionText + '</button>' +
          '<button type="button" class="danger" data-action="remove" data-id="' + esc(live.id) + '">删除</button>' +
        '</td>' +
      '</tr>';
    }).join('');
  }

  function sameList(a, b) {
    if (!a || !b || a.length !== b.length) {
      return false;
    }
    var x = a.slice().sort();
    var y = b.slice().sort();
    for (var i = 0; i < x.length; i += 1) {
      if (x[i] !== y[i]) {
        return false;
      }
    }
    return true;
  }

  function currentPreset(list) {
    if (!list || !list.length) {
      return 'none';
    }
    if (sameList(list, LAN_PRESET)) {
      return 'lan';
    }
    if (sameList(list, ALL_PRESET)) {
      return 'all';
    }
    return 'custom';
  }

  function selectedPreset() {
    var radios = document.querySelectorAll('input[name="bypass"]');
    for (var i = 0; i < radios.length; i += 1) {
      if (radios[i].checked) {
        return radios[i].value;
      }
    }
    return 'none';
  }

  function syncCustomState() {
    var box = $('bypass-custom');
    var custom = selectedPreset() === 'custom';
    box.disabled = !custom;
    // 切到自定义时把预设网段填进去，方便用户在其后追加 10.x / 172.16.x
    if (custom && !box.value.trim()) {
      box.value = LAN_PRESET.join('\n');
    }
  }

  // 录制目录：容器当前挂载的宿主机路径，以及宿主回调期望的路径（不一致说明还没重建容器）
  function renderRecord() {
    var rec = (state.panel && state.panel.record) || {};
    var host = rec.host_path || '';
    var desired = rec.desired_path || '';
    var pending = !!rec.pending;

    var pathEl = $('st-host-path');
    if (pathEl) {
      pathEl.textContent = host || '未获取到（容器尚未按新配置重建）';
    }

    var note = $('st-record-note');
    if (note) {
      var parts = [];
      if (rec.fallback_reason) {
        parts.push('注意：' + rec.fallback_reason + '。');
      }
      if (pending) {
        parts.push('已改为 ' + desired + '，在应用设置里「保存并重启」后生效。');
      } else if (rec.source === 'authorized') {
        parts.push('来源：应用设置里授权的目录。');
      } else if (rec.source === 'wizard') {
        parts.push('来源：应用设置里填写的路径。');
      } else if (rec.source === 'share') {
        parts.push('来源：应用自带共享目录（还没有授权其他目录）。');
      }
      note.textContent = parts.join(' ');
      note.className = rec.fallback_reason || pending ? 'warn' : 'hint';
    }

    var ov = $('ov-record');
    if (ov) {
      ov.textContent = host || '-';
      if (pending) {
        ov.textContent += '（重启后切换到 ' + desired + '）';
      }
    }
    var recDot = $('ov-record-dot');
    if (recDot) {
      recDot.className = 'dot ' + (pending || rec.fallback_reason ? 'warn' : 'ok');
    }
  }

  function renderNetwork() {
    var s = settings();
    var tc = state.panel.tc || {};
    $('limit-mbps').value = s.upload_limit_mbps || '0';
    $('limit-domains').value = s.upload_limit_domains || '';

    var preset = currentPreset(s.lan_bypass);
    var radios = document.querySelectorAll('input[name="bypass"]');
    for (var i = 0; i < radios.length; i += 1) {
      radios[i].checked = radios[i].value === preset;
    }
    $('bypass-custom').value = preset === 'custom' ? (s.lan_bypass || []).join('\n') : '';
    syncCustomState();
    $('update-mirrors').checked = !!s.update_mirrors;

    var status;
    if (!s.upload_limit_mbps || s.upload_limit_mbps === '0') {
      status = '上行限速：未启用';
    } else {
      status = '上行限速：' + s.upload_limit_mbps + ' Mbps';
    }
    status += '；免密范围：' + bypassText(s.lan_bypass);
    $('net-status').textContent = status;

    var appMbps = state.panel.app_limit_mbps || '';
    var appDomains = state.panel.app_limit_domains || '';
    var appNote = $('limit-app-note');
    if (appNote) {
      var appText = (!appMbps || appMbps === '0') ? '不限速' : appMbps + ' Mbps';
      if (!appMbps && !appDomains) {
        appNote.textContent = '应用设置没有传入限速值，面板设置不会被覆盖。';
      } else if (appMbps === s.upload_limit_mbps && appDomains === s.upload_limit_domains) {
        appNote.textContent = '与应用设置里的值一致（' + appText + '）。';
      } else {
        appNote.textContent = '应用设置里的值是 ' + appText + '，与这里不同；只有应用设置里的值被改动时才会覆盖这里。';
      }
    }

    var detail = '';
    if (tc && tc.ip_count) {
      detail = '已生效目标 ' + tc.ip_count + ' 个';
      if (tc.updated_at) {
        detail += '，更新于 ' + tc.updated_at;
      }
    } else if (tc && tc.error) {
      detail = '限速状态：' + tc.error;
    }
    $('net-status-detail').textContent = detail;
  }

  async function saveNetwork(event) {
    event.preventDefault();
    var preset = selectedPreset();
    var list = [];
    if (preset === 'lan') {
      list = LAN_PRESET.slice();
    } else if (preset === 'all') {
      list = ALL_PRESET.slice();
    } else if (preset === 'custom') {
      list = $('bypass-custom').value.split(/[\n,]/).map(function (item) {
        return item.trim();
      }).filter(function (item) {
        return item !== '';
      });
    }
    var body = {
      upload_limit_mbps: $('limit-mbps').value.trim(),
      upload_limit_domains: $('limit-domains').value.trim(),
      lan_bypass: list,
      update_mirrors: $('update-mirrors').checked
    };
    try {
      state.panel = await papi('settings', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      });
      renderNetwork();
      renderRecord();
      renderOverview();
      toast('已保存并生效');
      // 限速脚本要等域名解析完成才写状态，稍后重新拉一次，避免显示旧数据
      setTimeout(function () {
        loadPanel().catch(function () { /* 保持当前显示 */ });
      }, 1500);
    } catch (err) {
      toast(err.message, true);
    }
  }

  async function loadLogFiles() {
    var data = await papi('logs');
    state.logFiles = (data && data.files) || [];
    var select = $('log-file');
    select.innerHTML = state.logFiles.length
      ? state.logFiles.map(function (f) {
          return '<option value="' + esc(f.name) + '">' + esc(f.name) + '（' + formatBytes(f.size) + '）</option>';
        }).join('')
      : '<option value="">没有日志文件</option>';
  }

  async function loadLogTail() {
    var file = $('log-file').value;
    var query = 'logs/tail?lines=' + encodeURIComponent($('log-lines').value);
    if (file) {
      query += '&file=' + encodeURIComponent(file);
    }
    var data = await papi(query);
    $('log-content').textContent = (data && data.content) || '（日志为空）';
    if (data && data.file) {
      $('log-download').href = BASE + 'panel-api/logs/download?file=' + encodeURIComponent(data.file);
    }
  }

  function setAutoRefresh(on) {
    if (logTimer) {
      clearInterval(logTimer);
      logTimer = null;
    }
    if (on) {
      logTimer = setInterval(function () {
        if (state.activeTab === 'logs') {
          loadLogTail().catch(function (err) { toast(err.message, true); });
        }
      }, 10000);
    }
  }

  function renderStorage() {
    var s = state.storage;
    if (!s) {
      return;
    }
    $('st-files').textContent = String(s.file_count || 0);
    $('st-used').textContent = formatBytes(s.total_bytes);
    $('st-free').textContent = formatBytes(s.fs_free);
    $('st-total').textContent = formatBytes(s.fs_total);

    var dirs = s.dirs || [];
    $('st-dirs').innerHTML = dirs.length
      ? dirs.map(function (d) {
          return '<tr><td>' + esc(d.name) + '</td><td>' + esc(d.files) + '</td><td>' + formatBytes(d.size) + '</td></tr>';
        }).join('')
      : '<tr><td colspan="3" class="empty">还没有录制文件</td></tr>';

    var largest = s.largest || [];
    $('st-largest').innerHTML = largest.length
      ? largest.map(function (f) {
          return '<tr><td>' + esc(f.path) + '</td><td>' + formatBytes(f.size) + '</td><td>' + esc(f.modified) + '</td></tr>';
        }).join('')
      : '<tr><td colspan="3" class="empty">还没有录制文件</td></tr>';
  }

  async function loadStorage() {
    state.storage = await papi('storage');
    renderStorage();
    renderOverview();
  }

  async function loadConfig() {
    try {
      var data = await api('raw-config');
      $('config-text').value = (data && data.config) || '';
    } catch (err) {
      toast(err.message, true);
    }
  }

  async function saveConfig() {
    try {
      await api('raw-config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ config: $('config-text').value })
      });
      toast('配置已保存');
    } catch (err) {
      toast(err.message, true);
    }
  }

  async function loadPanel() {
    state.panel = await papi('settings');
    renderNetwork();
    renderRecord();
  }

  async function refresh() {
    try {
      var results = await Promise.all([api('info'), api('lives'), papi('settings')]);
      state.info = results[0] || {};
      state.lives = Array.isArray(results[1]) ? results[1] : [];
      state.panel = results[2] || {};
      renderOverview();
      renderRooms();
      renderNetwork();
      renderRecord();
      // 入口解析可能早于设置加载完成（那时还拿不到独立端口），拿到设置后补解析一次
      if (!state.entry || !state.entry.url) {
        refreshEntry();
      }
      if (state.activeTab === 'storage') {
        await loadStorage();
      }
    } catch (err) {
      toast(err.message, true);
    }
  }

  async function handleRoomAction(action, id) {
    try {
      if (action === 'remove') {
        if (!window.confirm('确定删除这个直播间？')) {
          return;
        }
        await api('lives/' + encodeURIComponent(id), { method: 'DELETE' });
        toast('已删除');
      } else {
        await api('lives/' + encodeURIComponent(id) + '/' + action);
        toast(action === 'start' ? '已开始监听' : '已停止监听');
      }
      await refresh();
    } catch (err) {
      toast(err.message, true);
    }
  }

  async function switchTab(name) {
    state.activeTab = name;
    var tabs = document.querySelectorAll('.tab');
    var panels = document.querySelectorAll('.panel');
    var i;
    for (i = 0; i < tabs.length; i += 1) {
      tabs[i].classList.toggle('active', tabs[i].getAttribute('data-tab') === name);
    }
    for (i = 0; i < panels.length; i += 1) {
      panels[i].classList.toggle('active', panels[i].id === 'tab-' + name);
    }

    try {
      if (name === 'overview') {
        await loadStorage();
        await loadNet();
      } else if (name === 'logs') {
        await loadLogFiles();
        await loadLogTail();
      } else if (name === 'storage') {
        await loadStorage();
      } else if (name === 'advanced') {
        await loadConfig();
      }
    } catch (err) {
      toast(err.message, true);
    }
  }

  function bind() {
    var tabs = document.querySelectorAll('.tab');
    for (var i = 0; i < tabs.length; i += 1) {
      tabs[i].addEventListener('click', function () {
        switchTab(this.getAttribute('data-tab'));
      });
    }

    $('refresh').addEventListener('click', function () {
      refreshEntry();
      refresh();
    });

    // 禁用状态的入口按钮不跳转，只提示原因
    var full = $('ov-open-full');
    if (full) {
      full.addEventListener('click', function (event) {
        if (full.getAttribute('aria-disabled') === 'true') {
          event.preventDefault();
          toast(state.entry ? '没有可用的独立端口，给不出完整界面地址' : '正在检测入口，请稍候再试', true);
        }
      });
    }
    $('config-save').addEventListener('click', saveConfig);
    $('config-reload').addEventListener('click', loadConfig);
    $('net-form').addEventListener('submit', saveNetwork);
    $('net-reload').addEventListener('click', function () {
      loadPanel().then(function () { toast('已重新载入'); }).catch(function (err) { toast(err.message, true); });
    });

    var radios = document.querySelectorAll('input[name="bypass"]');
    for (var j = 0; j < radios.length; j += 1) {
      radios[j].addEventListener('change', syncCustomState);
    }

    $('log-refresh').addEventListener('click', function () {
      loadLogTail().catch(function (err) { toast(err.message, true); });
    });
    $('log-file').addEventListener('change', function () {
      loadLogTail().catch(function (err) { toast(err.message, true); });
    });
    $('log-lines').addEventListener('change', function () {
      loadLogTail().catch(function (err) { toast(err.message, true); });
    });
    $('log-auto').addEventListener('change', function () {
      setAutoRefresh(this.checked);
    });

    $('rooms-body').addEventListener('click', function (event) {
      var target = event.target;
      if (!target || target.tagName !== 'BUTTON') {
        return;
      }
      handleRoomAction(target.getAttribute('data-action'), target.getAttribute('data-id'));
    });

    $('add-form').addEventListener('submit', async function (event) {
      event.preventDefault();
      var url = $('add-url').value.trim();
      if (!url) {
        return;
      }
      try {
        var added = await api('lives', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify([{ url: url, listen: $('add-listen').checked }])
        });
        if (!added || !added.length) {
          throw new Error('添加失败，请检查直播间地址');
        }
        $('add-url').value = '';
        toast('已添加 ' + added.length + ' 个直播间');
        await refresh();
      } catch (err) {
        toast(err.message, true);
      }
    });
  }

  bind();
  startNetTimer();
  startLiveTimer();
  refreshEntry();
  loadVersion().then(function () {
    renderOverview();
  });
  refresh().then(function () {
    return loadStorage().catch(function () { /* 存储读取失败不影响主界面 */ });
  }).then(function () {
    return loadNet();
  });
}());
