<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'

const wsState = ref('connecting')
const snapshot = ref(null)
const samples = ref([])
const localTime = ref(new Date())
const lastError = ref('')

let ws = null
let reconnectTimer = null
let clockTimer = null
let unmounting = false
let reconnectAttempt = 0
let prevTotals = null

const totals = computed(() => snapshot.value?.totals ?? { sessions: 0, packets: 0, bytes: 0, dropped: 0 })
const sessions = computed(() => snapshot.value?.sessions ?? [])
const clients = computed(() => snapshot.value?.clients ?? 0)
const activeGroups = computed(() => sessions.value.length)
const maxBps = computed(() => samples.value.reduce((m, s) => Math.max(m, s.bps), 0))
const speedBps = computed(() => (samples.value.length ? samples.value[samples.value.length - 1].bps : 0))
const speedPps = computed(() => (samples.value.length ? samples.value[samples.value.length - 1].pps : 0))
const leaseIP = computed(() => snapshot.value?.lease_ip || '未获取')

const wsLabel = computed(() => {
  if (wsState.value === 'connected') return '实时在线'
  if (wsState.value === 'connecting') return '连接中'
  return '已断开'
})

const localTimeText = computed(() =>
  localTime.value.toLocaleString('zh-CN', {
    hour12: false,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit'
  })
)

const sparkPoints = computed(() => {
  const data = samples.value
  if (!data.length) return { line: '', area: '' }
  const width = 600
  const height = 150
  const padX = 6
  const padY = 12
  const max = Math.max(maxBps.value, 1)
  const n = data.length
  const coords = data.map((s, i) => {
    const x = n === 1 ? width / 2 : padX + (i / (n - 1)) * (width - padX * 2)
    const y = height - padY - (s.bps / max) * (height - padY * 2)
    return [x, y]
  })
  const line = coords.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`).join(' ')
  const area = `${line} L${coords[coords.length - 1][0].toFixed(1)},${height} L${coords[0][0].toFixed(1)},${height} Z`
  return { line, area }
})

function formatNumber(n) {
  return Intl.NumberFormat('zh-CN').format(Number(n) || 0)
}

function formatBytes(n) {
  let value = Number(n) || 0
  if (value < 1024) return `${value} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let idx = -1
  do {
    value /= 1024
    idx += 1
  } while (value >= 1024 && idx < units.length - 1)
  return `${value.toFixed(value >= 100 ? 0 : value >= 10 ? 1 : 2)} ${units[idx]}`
}

function formatBps(n) {
  return `${formatBytes(n)}/s`
}

function formatUptime(seconds) {
  let s = Math.max(0, Number(seconds) || 0)
  const d = Math.floor(s / 86400)
  s %= 86400
  const h = Math.floor(s / 3600)
  s %= 3600
  const m = Math.floor(s / 60)
  s = Math.floor(s % 60)
  if (d > 0) return `${d}天 ${h}小时 ${m}分`
  if (h > 0) return `${h}小时 ${m}分 ${s}秒`
  if (m > 0) return `${m}分 ${s}秒`
  return `${s}秒`
}

function handleSnapshot(data) {
  const t = data.totals ?? { bytes: 0, packets: 0 }
  if (prevTotals) {
    const dt = (Number(data.uptime_seconds) || 0) - (Number(prevTotals.uptime_seconds) || 0)
    if (dt > 0) {
      const bps = Math.max(0, (Number(t.bytes) - prevTotals.bytes) / dt)
      const pps = Math.max(0, (Number(t.packets) - prevTotals.packets) / dt)
      samples.value.push({ at: Date.now(), bps, pps })
      if (samples.value.length > 60) samples.value.shift()
    }
  }
  prevTotals = {
    uptime_seconds: Number(data.uptime_seconds) || 0,
    bytes: Number(t.bytes) || 0,
    packets: Number(t.packets) || 0
  }
  snapshot.value = data
}

function scheduleReconnect() {
  if (unmounting) return
  const delay = Math.min(8000, Math.round(1000 * Math.pow(1.6, reconnectAttempt)))
  reconnectAttempt += 1
  clearTimeout(reconnectTimer)
  reconnectTimer = setTimeout(connect, delay)
}

function connect() {
  if (unmounting) return
  wsState.value = 'connecting'
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  const url = `${proto}://${location.host}/status`
  try {
    ws = new WebSocket(url)
  } catch (err) {
    lastError.value = String(err)
    wsState.value = 'disconnected'
    scheduleReconnect()
    return
  }
  ws.onopen = () => {
    wsState.value = 'connected'
    lastError.value = ''
    reconnectAttempt = 0
  }
  ws.onmessage = (event) => {
    try {
      handleSnapshot(JSON.parse(event.data))
    } catch (err) {
      console.warn('invalid status payload', err)
    }
  }
  ws.onerror = () => {
    lastError.value = '连接异常'
  }
  ws.onclose = () => {
    ws = null
    if (unmounting) return
    wsState.value = 'disconnected'
    scheduleReconnect()
  }
}

function manualReconnect() {
  reconnectAttempt = 0
  clearTimeout(reconnectTimer)
  if (ws) {
    try {
      ws.onclose = null
      ws.close()
    } catch {
      // ignore
    }
    ws = null
  }
  connect()
}

async function copyStream(row) {
  const url = `${location.protocol}//${location.host}/udp/${row.group}:${row.port}`
  try {
    await navigator.clipboard.writeText(url)
    ElMessage.success(`已复制：${url}`)
  } catch {
    ElMessage.info(url)
  }
}

onMounted(() => {
  connect()
  clockTimer = setInterval(() => {
    localTime.value = new Date()
  }, 1000)
})

onBeforeUnmount(() => {
  unmounting = true
  clearTimeout(reconnectTimer)
  clearInterval(clockTimer)
  if (ws) {
    try {
      ws.close()
    } catch {
      // ignore
    }
  }
})
</script>

<template>
  <div class="app-shell">
    <div class="bg-orb orb-a"></div>
    <div class="bg-orb orb-b"></div>
    <div class="bg-orb orb-c"></div>

    <header class="topbar glass">
      <div class="brand">
        <div class="logo">
          <svg viewBox="0 0 48 48" aria-hidden="true">
            <defs>
              <linearGradient id="logoGrad" x1="0" y1="0" x2="1" y2="1">
                <stop offset="0" stop-color="#22d3ee" />
                <stop offset="1" stop-color="#8b5cf6" />
              </linearGradient>
            </defs>
            <rect x="2" y="2" width="44" height="44" rx="13" fill="url(#logoGrad)" />
            <path d="M12 18h24v12H12z" fill="rgba(255,255,255,.92)" />
            <circle cx="24" cy="24" r="4" fill="#07111f" />
          </svg>
        </div>
        <div>
          <h1>IPTV Proxy</h1>
          <p>组播转 HTTP · 实时状态面板</p>
        </div>
      </div>
      <div class="top-actions">
        <span class="version-pill">v{{ snapshot?.version || '—' }}</span>
        <span :class="['conn-pill', wsState]">
          <i class="dot"></i>{{ wsLabel }}
        </span>
        <button class="ghost-btn" type="button" @click="manualReconnect">重新连接</button>
      </div>
    </header>

    <main>
      <section class="hero glass">
        <div class="hero-head">
          <div>
            <p class="eyebrow">LIVE OVERVIEW</p>
            <h2>实时运行概览</h2>
            <p class="sub">WebSocket 主动推送 · 服务端每秒快照</p>
          </div>
          <div class="clock">
            <span>当前时间</span>
            <strong>{{ localTimeText }}</strong>
          </div>
        </div>

        <div class="stats-grid">
          <div class="stat-card cyan">
            <span class="stat-label">认证接口 IP</span>
            <strong class="stat-value mono">{{ leaseIP }}</strong>
            <span class="stat-foot">IGMP 源地址</span>
          </div>
          <div class="stat-card violet">
            <span class="stat-label">在线客户端</span>
            <strong class="stat-value">{{ formatNumber(clients) }}</strong>
            <span class="stat-foot">HTTP 订阅连接</span>
          </div>
          <div class="stat-card emerald">
            <span class="stat-label">活跃组播会话</span>
            <strong class="stat-value">{{ formatNumber(activeGroups) }}</strong>
            <span class="stat-foot">已加入组播组</span>
          </div>
          <div class="stat-card amber">
            <span class="stat-label">实时吞吐</span>
            <strong class="stat-value">{{ formatBps(speedBps) }}</strong>
            <span class="stat-foot">{{ formatNumber(speedPps) }} pkt/s</span>
          </div>
          <div class="stat-card blue">
            <span class="stat-label">累计流量</span>
            <strong class="stat-value">{{ formatBytes(totals.bytes) }}</strong>
            <span class="stat-foot">{{ formatNumber(totals.packets) }} 包</span>
          </div>
          <div class="stat-card rose">
            <span class="stat-label">运行时间</span>
            <strong class="stat-value small">{{ formatUptime(snapshot?.uptime_seconds) }}</strong>
            <span class="stat-foot">丢包 {{ formatNumber(totals.dropped) }}</span>
          </div>
        </div>
      </section>

      <section class="content-grid">
        <div class="panel glass traffic-panel">
          <header class="panel-head">
            <div>
              <h3>实时吞吐曲线</h3>
              <p class="panel-sub">最近 60 个采样点</p>
            </div>
            <div class="rate-pill">
              <span>{{ formatBps(speedBps) }}</span>
              <small>峰值 {{ formatBps(maxBps) }}</small>
            </div>
          </header>
          <div class="spark-wrap">
            <svg class="spark" viewBox="0 0 600 150" preserveAspectRatio="none" role="img" aria-label="吞吐曲线">
              <defs>
                <linearGradient id="areaGrad" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0" stop-color="#22d3ee" stop-opacity="0.42" />
                  <stop offset="1" stop-color="#22d3ee" stop-opacity="0.02" />
                </linearGradient>
                <linearGradient id="lineGrad" x1="0" y1="0" x2="1" y2="0">
                  <stop offset="0" stop-color="#22d3ee" />
                  <stop offset="1" stop-color="#8b5cf6" />
                </linearGradient>
              </defs>
              <g class="grid-lines">
                <line x1="0" y1="25" x2="600" y2="25" />
                <line x1="0" y1="75" x2="600" y2="75" />
                <line x1="0" y1="125" x2="600" y2="125" />
              </g>
              <path v-if="sparkPoints.area" :d="sparkPoints.area" fill="url(#areaGrad)" />
              <path v-if="sparkPoints.line" :d="sparkPoints.line" fill="none" stroke="url(#lineGrad)" stroke-width="3" stroke-linejoin="round" stroke-linecap="round" />
            </svg>
            <div v-if="!samples.length" class="spark-empty">等待采样数据…</div>
          </div>
        </div>

        <div class="panel glass info-panel">
          <header class="panel-head">
            <div>
              <h3>接入信息</h3>
              <p class="panel-sub">协议与端点</p>
            </div>
          </header>
          <div class="info-list">
            <div class="info-row">
              <span>状态推送</span>
              <code>WS /status</code>
            </div>
            <div class="info-row">
              <span>组播转 HTTP</span>
              <code>GET /udp/&lt;group&gt;:&lt;port&gt;</code>
            </div>
            <div class="info-row">
              <span>RTP 别名</span>
              <code>GET /rtp/&lt;group&gt;:&lt;port&gt;</code>
            </div>
            <div class="info-row">
              <span>健康检查</span>
              <code>GET /healthz</code>
            </div>
            <div class="info-row">
              <span>服务地址</span>
              <code>{{ typeof location !== 'undefined' ? location.host : '' }}</code>
            </div>
          </div>
          <p v-if="lastError" class="error-tip">{{ lastError }}</p>
        </div>
      </section>

      <section class="panel glass sessions-panel">
        <header class="panel-head">
          <div>
            <h3>活跃组播会话</h3>
            <p class="panel-sub">点击操作可复制播放地址</p>
          </div>
          <span class="count-badge">{{ sessions.length }}</span>
        </header>

        <el-table v-if="sessions.length" :data="sessions" class="dark-table" row-key="group">
          <el-table-column prop="group" label="组播组" min-width="150">
            <template #default="{ row }">
              <span class="mono group-chip">{{ row.group }}</span>
            </template>
          </el-table-column>
          <el-table-column prop="port" label="端口" width="100">
            <template #default="{ row }">
              <span class="mono">{{ row.port }}</span>
            </template>
          </el-table-column>
          <el-table-column prop="clients" label="客户端" width="100" align="center" />
          <el-table-column prop="packets" label="包数" min-width="120" align="right">
            <template #default="{ row }">{{ formatNumber(row.packets) }}</template>
          </el-table-column>
          <el-table-column prop="bytes" label="流量" min-width="130" align="right">
            <template #default="{ row }">{{ formatBytes(row.bytes) }}</template>
          </el-table-column>
          <el-table-column prop="dropped" label="丢包" width="100" align="right">
            <template #default="{ row }">
              <span :class="{ 'warn-text': row.dropped > 0 }">{{ formatNumber(row.dropped) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="120" align="center">
            <template #default="{ row }">
              <button class="copy-btn" type="button" @click="copyStream(row)">复制地址</button>
            </template>
          </el-table-column>
        </el-table>

        <div v-else class="empty-state">
          <div class="empty-orb">◎</div>
          <strong>暂无活跃组播会话</strong>
          <span>当有客户端请求 /udp/&lt;组播地址&gt;:&lt;端口&gt; 时会自动显示在这里</span>
        </div>
      </section>
    </main>

    <footer>IPTV Proxy · Embedded Live Dashboard</footer>
  </div>
</template>
