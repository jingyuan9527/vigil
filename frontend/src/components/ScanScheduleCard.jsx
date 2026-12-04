import { useEffect, useRef, useState } from 'react'
import { api } from '../api/client'
import Icon from './Icon'

// 扫描计划编辑器：一级「按间隔 / 按日历」，二级「每天 / 每周 / 每月 / 自定义 Cron」。
// 所有预设都会即时生成标准 5 段表达式并展示；运行时间预览由后端计算，
// 前端不重复实现 Cron 解析。时间语义统一为服务器本地时区（与后端 time.Local 一致）。

const INTERVAL_UNITS = [
  { label: '秒', sec: 1 },
  { label: '分钟', sec: 60 },
  { label: '小时', sec: 3600 },
  { label: '天', sec: 86400 },
]

const INTERVAL_PRESETS = [
  { label: '30 分钟', sec: 1800 },
  { label: '1 小时', sec: 3600 },
  { label: '6 小时', sec: 21600 },
  { label: '12 小时', sec: 43200 },
  { label: '24 小时', sec: 86400 },
]

const WEEKDAYS = [
  { value: 1, label: '一', name: '周一' },
  { value: 2, label: '二', name: '周二' },
  { value: 3, label: '三', name: '周三' },
  { value: 4, label: '四', name: '周四' },
  { value: 5, label: '五', name: '周五' },
  { value: 6, label: '六', name: '周六' },
  { value: 0, label: '日', name: '周日' },
]

const HOUR_GROUPS = [
  { label: '凌晨', start: 0, end: 5 },
  { label: '早晨', start: 6, end: 11 },
  { label: '下午', start: 12, end: 17 },
  { label: '晚上', start: 18, end: 23 },
]

const CAL_PRESETS = [
  { key: 'daily', label: '每天' },
  { key: 'weekly', label: '每周' },
  { key: 'monthly', label: '每月' },
  { key: 'custom', label: '自定义 Cron' },
]

const CRON_FIELD_LABELS = ['分', '时', '日', '月', '周']
const DEFAULT_CUSTOM_CRON = '0 9 * * 1-5'
const WEEKDAY_NAMES = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

const pad2 = (n) => String(n).padStart(2, '0')

function splitInterval(sec) {
  sec = Math.max(0, sec || 0)
  for (const u of [...INTERVAL_UNITS].reverse()) {
    if (sec > 0 && sec % u.sec === 0) return { v: sec / u.sec, unit: u.sec }
  }
  return { v: sec, unit: 1 }
}

function parseHHMM(s) {
  const m = /^(\d{1,2}):(\d{1,2})$/.exec(s || '')
  if (!m) return null
  const h = Number(m[1])
  const min = Number(m[2])
  if (h > 23 || min > 59) return null
  return `${pad2(h)}:${pad2(min)}`
}

// analyzeCron 把表达式反解成页面可编辑的形态；无法归类时落到 custom。
function analyzeCron(expr) {
  const fields = String(expr || '').trim().split(/\s+/).filter(Boolean)
  const fallback = { kind: 'custom', time: '09:00', days: [1], monthDay: 1 }
  if (fields.length !== 5) return fallback

  const [mi, h, dom, mon, dow] = fields
  const numeric = (s) => /^\d{1,2}$/.test(s)
  const timeOk = numeric(mi) && numeric(h) && Number(mi) < 60 && Number(h) < 24
  const time = timeOk ? `${pad2(Number(h))}:${pad2(Number(mi))}` : '09:00'
  const domStar = dom === '*'
  const monStar = mon === '*'
  const dowStar = dow === '*'

  let kind = 'custom'
  if (timeOk && monStar) {
    if (domStar && dowStar) kind = 'daily'
    else if (domStar && /^[\d,]+$/.test(dow)) kind = 'weekly'
    else if (dowStar && /^\d{1,2}$/.test(dom) && Number(dom) >= 1 && Number(dom) <= 31) kind = 'monthly'
  }

  let days = [1]
  if (kind === 'weekly') {
    const list = dow.split(',').map((d) => Number(d === '7' ? 0 : d))
    days = WEEKDAYS.filter((w) => list.includes(w.value)).map((w) => w.value)
    if (days.length === 0) kind = 'custom'
  }

  return { kind, time, days, monthDay: kind === 'monthly' ? Number(dom) : 1 }
}

function buildCron(kind, time, days, monthDay) {
  const [h, m] = (time || '09:00').split(':').map(Number)
  const head = `${m || 0} ${h || 0}`
  if (kind === 'weekly') {
    const list = WEEKDAYS.map((w) => w.value).filter((d) => (days || []).includes(d))
    return `${head} * * ${list.length ? list.join(',') : 1}`
  }
  if (kind === 'monthly') return `${head} ${monthDay || 1} * *`
  return `${head} * * *`
}

function fmtRun(value, short = false) {
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return '—'
  const now = new Date()
  const hhmm = `${pad2(d.getHours())}:${pad2(d.getMinutes())}`
  const tomorrow = new Date(now)
  tomorrow.setDate(now.getDate() + 1)
  const sameDay = (a, b) => a.toDateString() === b.toDateString()
  if (sameDay(d, now)) return `今天 ${hhmm}`
  if (sameDay(d, tomorrow)) return `明天 ${hhmm}`
  const md = `${d.getMonth() + 1}/${d.getDate()}`
  return short ? `${md} ${hhmm}` : `${md} ${WEEKDAY_NAMES[d.getDay()]} ${hhmm}`
}

function relativeRun(value) {
  const diff = new Date(value).getTime() - Date.now()
  if (Number.isNaN(diff)) return ''
  if (diff <= 0) return '即将运行'
  const minutes = Math.round(diff / 60000)
  if (minutes < 1) return '不到 1 分钟后'
  if (minutes < 60) return `${minutes} 分钟后`
  const hours = Math.floor(minutes / 60)
  const restMin = minutes % 60
  if (hours < 24) return restMin ? `${hours} 小时 ${restMin} 分钟后` : `${hours} 小时后`
  const days = Math.floor(hours / 24)
  const restHour = hours % 24
  return restHour ? `${days} 天 ${restHour} 小时后` : `${days} 天后`
}

const chipCls = (active) =>
  `rounded-lg px-2.5 py-1 text-xs font-medium transition-colors ${
    active
      ? 'bg-zinc-900 text-white shadow-sm dark:bg-white dark:text-zinc-900'
      : 'bg-zinc-100 text-zinc-600 hover:bg-zinc-200 dark:bg-zinc-800 dark:text-zinc-300 dark:hover:bg-zinc-700'
  }`

function ModeIcon({ name }) {
  const common = {
    width: 13,
    height: 13,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 2,
    strokeLinecap: 'round',
    strokeLinejoin: 'round',
    'aria-hidden': true,
  }
  if (name === 'interval') {
    return (
      <svg {...common}>
        <path d="M17 2l4 4-4 4" />
        <path d="M3 11v-1a4 4 0 0 1 4-4h14" />
        <path d="M7 22l-4-4 4-4" />
        <path d="M21 13v1a4 4 0 0 1-4 4H3" />
      </svg>
    )
  }
  return (
    <svg {...common}>
      <rect x="3" y="4" width="18" height="17" rx="2" />
      <path d="M16 2v4M8 2v4M3 10h18" />
    </svg>
  )
}

function TimeField({ value, onChange }) {
  const t = parseHHMM(value) || '09:00'
  const [hour, minute] = t.split(':').map(Number)
  const pick = (part, v) => onChange(`${pad2(part === 'hour' ? v : hour)}:${pad2(part === 'minute' ? v : minute)}`)
  return (
    <div className="inline-flex items-center gap-0.5 rounded-xl border border-zinc-200 bg-white py-1 pl-2 pr-1.5 shadow-sm transition-colors focus-within:border-blue-500 focus-within:ring-2 focus-within:ring-blue-500/20 dark:border-zinc-700 dark:bg-zinc-800">
      <svg className="mr-0.5 h-3.5 w-3.5 shrink-0 text-zinc-400 dark:text-zinc-500" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <circle cx="12" cy="12" r="9" />
        <path d="M12 7v5l3 2" />
      </svg>
      <select
        aria-label="小时"
        value={hour}
        onChange={(e) => pick('hour', Number(e.target.value))}
        className="w-10 cursor-pointer appearance-none bg-transparent py-1 text-center text-sm font-semibold tabular-nums text-zinc-900 outline-none dark:text-zinc-100"
      >
        {HOUR_GROUPS.map((g) => (
          <optgroup key={g.label} label={g.label}>
            {Array.from({ length: g.end - g.start + 1 }, (_, i) => g.start + i).map((h) => (
              <option key={h} value={h}>{pad2(h)}</option>
            ))}
          </optgroup>
        ))}
      </select>
      <span className="pb-0.5 text-sm font-semibold text-zinc-300 dark:text-zinc-600">:</span>
      <select
        aria-label="分钟"
        value={minute}
        onChange={(e) => pick('minute', Number(e.target.value))}
        className="w-10 cursor-pointer appearance-none bg-transparent py-1 text-center text-sm font-semibold tabular-nums text-zinc-900 outline-none dark:text-zinc-100"
      >
        {Array.from({ length: 60 }, (_, i) => (
          <option key={i} value={i}>{pad2(i)}</option>
        ))}
      </select>
    </div>
  )
}

export default function ScanScheduleCard({ form, onChange, onValidityChange, dirty, resetToken = 0 }) {
  const mode = form.scan_mode === 'daily' || form.scan_mode === 'cron' ? form.scan_mode : 'interval'
  const calendar = mode !== 'interval'

  const [kind, setKind] = useState(() => (form.scan_mode === 'cron' ? analyzeCron(form.scan_cron).kind : 'daily'))
  const lastKindRef = useRef(kind)
  const [draft, setDraft] = useState(() => splitInterval(form.scan_interval || 0))
  const [preview, setPreview] = useState(null)
  const [previewKey, setPreviewKey] = useState('')
  const [previewFailed, setPreviewFailed] = useState(false)
  const [copied, setCopied] = useState(false)

  // 父级重新加载 / 放弃更改时，按服务器值重新归类预设
  const resetRef = useRef(resetToken)
  useEffect(() => {
    if (resetRef.current === resetToken) return
    resetRef.current = resetToken
    const k = form.scan_mode === 'cron' ? analyzeCron(form.scan_cron).kind : 'daily'
    setKind(k)
    lastKindRef.current = k
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resetToken])

  // 外部（放弃更改 / 保存回填）改动间隔值时同步输入框草稿
  useEffect(() => {
    if ((form.scan_interval || 0) !== draft.v * draft.unit) setDraft(splitInterval(form.scan_interval || 0))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [form.scan_interval])

  const info = analyzeCron(form.scan_cron)
  const time = mode === 'cron' ? info.time : (parseHHMM(form.scan_daily_time) || '09:00')
  const days = info.kind === 'weekly' ? info.days : [1]
  const monthDay = info.kind === 'monthly' ? info.monthDay : 1
  const interval = form.scan_interval || 0
  const intervalDisabled = mode === 'interval' && interval <= 0

  const previewPayloadKey = `${mode}|${interval}|${form.scan_daily_time || ''}|${form.scan_cron || ''}`

  // 预览：输入停顿 250ms 后请求后端，前端不实现 Cron 解析
  useEffect(() => {
    let cancelled = false
    const timer = setTimeout(() => {
      api
        .scanPreview({
          scan_mode: mode,
          scan_interval: interval,
          scan_daily_time: form.scan_daily_time || '',
          scan_cron: form.scan_cron || '',
        })
        .then((p) => {
          if (cancelled) return
          setPreview(p)
          setPreviewFailed(false)
          setPreviewKey(previewPayloadKey)
        })
        .catch(() => {
          if (cancelled) return
          setPreview(null)
          setPreviewFailed(true)
          setPreviewKey(previewPayloadKey)
        })
    }, 250)
    return () => {
      cancelled = true
      clearTimeout(timer)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [previewPayloadKey])

  const fresh = previewKey === previewPayloadKey ? preview : null
  const localError =
    mode === 'interval' && interval > 0 && interval < 30
      ? '自动扫描间隔至少 30 秒（设为 0 可关闭）'
      : mode === 'cron' && !(form.scan_cron || '').trim()
        ? '请填写 Cron 表达式'
        : ''
  const error = localError || (fresh && !fresh.valid ? fresh.error : '')
  const valid = !error

  const validityRef = useRef(onValidityChange)
  validityRef.current = onValidityChange
  useEffect(() => {
    validityRef.current?.(valid)
  }, [valid])

  const expression = mode === 'daily' ? buildCron('daily', time) : (form.scan_cron || '').trim()
  const fieldBoxes = expression.split(/\s+/).filter(Boolean)
  const boxes = fieldBoxes.length === 5 ? fieldBoxes : ['—', '—', '—', '—', '—']
  const runs = fresh?.next_runs || []
  const disabled = fresh ? fresh.disabled : intervalDisabled

  const offset = fresh?.utc_offset_minutes ?? -new Date().getTimezoneOffset()
  const offsetAbs = Math.abs(offset)
  const zoneName = fresh?.timezone && fresh.timezone !== 'Local' ? `${fresh.timezone} · ` : ''
  const tzLabel = `${zoneName}UTC${offset >= 0 ? '+' : '-'}${pad2(Math.floor(offsetAbs / 60))}:${pad2(offsetAbs % 60)}`

  const applyKind = (k) => {
    if (k === 'daily') {
      onChange({ scan_mode: 'daily', scan_daily_time: time })
      return
    }
    if (k === 'custom') {
      const expr = mode === 'cron' && (form.scan_cron || '').trim() ? form.scan_cron : DEFAULT_CUSTOM_CRON
      onChange({ scan_mode: 'cron', scan_cron: expr })
      return
    }
    onChange({ scan_mode: 'cron', scan_cron: buildCron(k, time, days, monthDay) })
  }

  const switchMode = (next) => {
    if (next === 'interval') {
      onChange({ scan_mode: 'interval' })
      return
    }
    const k = lastKindRef.current || 'daily'
    setKind(k)
    applyKind(k)
  }

  const selectKind = (k) => {
    setKind(k)
    lastKindRef.current = k
    applyKind(k)
  }

  const setTime = (v) => {
    if (kind === 'daily') {
      onChange({ scan_mode: 'daily', scan_daily_time: v })
      return
    }
    onChange({ scan_mode: 'cron', scan_cron: buildCron(kind, v, days, monthDay) })
  }

  const toggleDay = (value) => {
    const set = new Set(days)
    if (set.has(value)) {
      if (set.size === 1) return // 至少保留一天，避免生成非法表达式
      set.delete(value)
    } else {
      set.add(value)
    }
    const nextDays = WEEKDAYS.filter((w) => set.has(w.value)).map((w) => w.value)
    onChange({ scan_mode: 'cron', scan_cron: buildCron('weekly', time, nextDays, monthDay) })
  }

  const setMonthDay = (raw) => {
    const v = Math.min(31, Math.max(1, parseInt(raw, 10) || 1))
    onChange({ scan_mode: 'cron', scan_cron: buildCron('monthly', time, days, v) })
  }

  const copyExpression = async () => {
    try {
      await navigator.clipboard.writeText(expression)
      setCopied(true)
      setTimeout(() => setCopied(false), 1600)
    } catch {
      setCopied(false)
    }
  }

  // 右栏读数：三种状态（关闭 / 待修正 / 正常）
  const readout = disabled
    ? { tone: 'muted', title: '已关闭', hint: '仅手动触发' }
    : error
      ? { tone: 'error', title: '待修正', hint: localError || '表达式格式不正确' }
      : runs.length === 0
        ? { tone: 'muted', title: '计算中…', hint: '正在读取调度配置' }
        : { tone: 'ok', title: fmtRun(runs[0]), hint: relativeRun(runs[0]) }

  return (
    <section className="overflow-hidden rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900">
      {/* 标题 + 一级模式：与设置页其它卡片共用同一套头部排版 */}
      <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-zinc-100 px-3 py-2 dark:border-zinc-800">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">扫描计划</h2>
            {dirty && (
              <span className="flex items-center gap-1 text-[11px] font-medium text-amber-600 dark:text-amber-400">
                <span className="h-1.5 w-1.5 rounded-full bg-amber-500" aria-hidden="true" />
                未保存
              </span>
            )}
          </div>
          <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">决定多久检查一次镜像更新；保存后立即重排下次运行</p>
        </div>

        <div className="flex shrink-0 rounded-lg bg-zinc-100 p-0.5 dark:bg-zinc-800" role="tablist" aria-label="调度方式">
          {[
            { key: 'interval', label: '按间隔' },
            { key: 'calendar', label: '按日历' },
          ].map((m) => {
            const on = m.key === 'calendar' ? calendar : !calendar
            return (
              <button
                key={m.key}
                type="button"
                role="tab"
                aria-selected={on}
                onClick={() => switchMode(m.key)}
                className={`flex items-center gap-1 rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors ${
                  on
                    ? 'bg-white text-zinc-900 shadow-sm dark:bg-zinc-700 dark:text-white'
                    : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'
                }`}
              >
                <ModeIcon name={m.key === 'calendar' ? 'calendar' : 'interval'} />
                {m.label}
              </button>
            )
          })}
        </div>
      </header>

      {/* 编辑区 + 下次运行读数：宽屏左右分栏，窄屏上下堆叠 */}
      <div className="flex flex-col gap-5 px-3 py-2.5 xl:flex-row xl:gap-6">
        <div className="min-w-0 flex-1">
          {!calendar ? (
            <div>
              <div className="flex flex-wrap items-center gap-2.5">
                <div
                  className={`inline-flex items-center overflow-hidden rounded-xl border bg-white shadow-sm transition-colors focus-within:border-blue-500 focus-within:ring-2 focus-within:ring-blue-500/20 dark:bg-zinc-800 ${
                    error ? 'border-rose-400' : 'border-zinc-200 dark:border-zinc-700'
                  }`}
                >
                  <span className="pl-3 pr-1.5 text-xs text-zinc-400 dark:text-zinc-500">每</span>
                  <input
                    type="number"
                    min="0"
                    step="1"
                    inputMode="numeric"
                    aria-label="扫描间隔"
                    value={draft.v}
                    onChange={(e) => {
                      const v = Math.max(0, Math.min(999999, parseInt(e.target.value, 10) || 0))
                      setDraft((d) => ({ ...d, v }))
                      onChange({ scan_interval: v * draft.unit })
                    }}
                    className="w-14 bg-transparent py-2.5 pr-1 text-right text-sm font-semibold tabular-nums text-zinc-900 outline-none dark:text-zinc-100"
                  />
                  <select
                    aria-label="间隔单位"
                    value={draft.unit}
                    onChange={(e) => {
                      const u = Number(e.target.value)
                      const v = Math.max(0, Math.round((draft.v * draft.unit) / u))
                      setDraft({ v, unit: u })
                      onChange({ scan_interval: v * u })
                    }}
                    className="h-11 cursor-pointer border-l border-zinc-100 bg-transparent pl-2.5 pr-2 text-sm text-zinc-600 outline-none dark:border-zinc-700 dark:text-zinc-300"
                  >
                    {INTERVAL_UNITS.map((u) => (
                      <option key={u.sec} value={u.sec}>{u.label}</option>
                    ))}
                  </select>
                </div>
                <span className="text-xs text-zinc-400 dark:text-zinc-500">自动扫描一次 · 设为 0 可关闭</span>
              </div>

              <div className="mt-2.5 flex flex-wrap items-center gap-1.5">
                <span className="mr-0.5 text-[11px] text-zinc-400 dark:text-zinc-500">常用</span>
                {INTERVAL_PRESETS.map((p) => (
                  <button
                    key={p.sec}
                    type="button"
                    onClick={() => {
                      setDraft(splitInterval(p.sec))
                      onChange({ scan_interval: p.sec })
                    }}
                    className={chipCls(interval === p.sec)}
                  >
                    {p.label}
                  </button>
                ))}
              </div>

              {error && (
                <p className="mt-2 flex items-center gap-1.5 text-xs text-rose-500">
                  <Icon name="alert" size={13} strokeWidth={2.4} />
                  {error}
                </p>
              )}
            </div>
          ) : (
            <div>
              <div className="flex flex-wrap items-center gap-1.5">
                {CAL_PRESETS.map((p) => (
                  <button key={p.key} type="button" aria-pressed={kind === p.key} onClick={() => selectKind(p.key)} className={chipCls(kind === p.key)}>
                    {p.label}
                  </button>
                ))}
              </div>

              {kind === 'custom' ? (
                <p className="mt-3 text-xs text-zinc-400 dark:text-zinc-500">
                  直接填写标准 5 段表达式，下方实时校验并给出最近三次运行时间。
                </p>
              ) : (
                <div className="mt-4">
                  <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
                    {kind === 'weekly' && (
                      <div className="flex items-center gap-2.5">
                        <span className="text-xs text-zinc-400 dark:text-zinc-500">星期</span>
                        <div className="flex flex-wrap gap-1">
                          {WEEKDAYS.map((w) => {
                            const on = days.includes(w.value)
                            return (
                              <button
                                key={w.value}
                                type="button"
                                aria-pressed={on}
                                aria-label={w.name}
                                onClick={() => toggleDay(w.value)}
                                className={`h-10 w-10 rounded-lg text-sm font-medium transition-all sm:h-9 sm:w-9 ${
                                  on
                                    ? 'bg-zinc-900 text-white shadow-sm dark:bg-white dark:text-zinc-900'
                                    : 'bg-zinc-100 text-zinc-500 hover:bg-zinc-200 dark:bg-zinc-800 dark:text-zinc-400 dark:hover:bg-zinc-700'
                                }`}
                              >
                                {w.label}
                              </button>
                            )
                          })}
                        </div>
                      </div>
                    )}

                    {kind === 'monthly' && (
                      <div className="flex items-center gap-2.5">
                        <span className="text-xs text-zinc-400 dark:text-zinc-500">日期</span>
                        <div className="inline-flex items-center gap-1.5 rounded-xl border border-zinc-200 bg-white px-2.5 py-1 shadow-sm transition-colors focus-within:border-blue-500 focus-within:ring-2 focus-within:ring-blue-500/20 dark:border-zinc-700 dark:bg-zinc-800">
                          <span className="text-xs text-zinc-400 dark:text-zinc-500">每月</span>
                          <input
                            type="number"
                            min="1"
                            max="31"
                            aria-label="每月第几天"
                            value={monthDay}
                            onChange={(e) => setMonthDay(e.target.value)}
                            className="w-10 bg-transparent py-1 text-center text-sm font-semibold tabular-nums text-zinc-900 outline-none dark:text-zinc-100"
                          />
                          <span className="text-xs text-zinc-400 dark:text-zinc-500">日</span>
                        </div>
                      </div>
                    )}

                    <div className="flex items-center gap-2.5">
                      <span className="text-xs text-zinc-400 dark:text-zinc-500">时间</span>
                      <TimeField value={time} onChange={setTime} />
                    </div>
                  </div>

                  {kind === 'monthly' && (
                    <p className="mt-2 text-[11px] text-zinc-400 dark:text-zinc-500">当月没有该日期时自动跳过</p>
                  )}
                </div>
              )}

              {/* Cron 表达式读数 */}
              <div
                className={`mt-3 rounded-xl border px-3 py-2 transition-colors ${
                  error
                    ? 'border-rose-200 bg-rose-50/40 dark:border-rose-900/50 dark:bg-rose-950/15'
                    : 'border-zinc-100 bg-zinc-50/70 dark:border-zinc-800 dark:bg-zinc-800/30'
                }`}
              >
                <div className="flex items-center justify-between gap-3">
                  <span className="text-[10px] font-semibold uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">Cron 表达式</span>
                  <button
                    type="button"
                    onClick={copyExpression}
                    disabled={!expression}
                    className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-zinc-400 transition-colors hover:bg-white hover:text-zinc-600 disabled:opacity-40 dark:hover:bg-zinc-700 dark:hover:text-zinc-200"
                  >
                    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                      <rect x="9" y="9" width="12" height="12" rx="2" />
                      <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
                    </svg>
                    {copied ? '已复制' : '复制'}
                  </button>
                </div>

                {kind === 'custom' ? (
                  <input
                    type="text"
                    spellCheck={false}
                    autoComplete="off"
                    aria-label="Cron 表达式"
                    aria-invalid={!!error}
                    value={form.scan_cron || ''}
                    onChange={(e) => onChange({ scan_mode: 'cron', scan_cron: e.target.value })}
                    placeholder="分 时 日 月 周，如 0 3 * * *"
                    className={`mt-2 w-full rounded-lg border bg-white px-2.5 py-1.5 font-mono text-sm tracking-wider text-zinc-900 outline-none transition-colors dark:bg-zinc-900 dark:text-zinc-100 ${
                      error
                        ? 'border-rose-300 focus:border-rose-400 focus:ring-2 focus:ring-rose-500/20 dark:border-rose-800'
                        : 'border-zinc-200 focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20 dark:border-zinc-700'
                    }`}
                  />
                ) : (
                  <div className="mt-2 flex flex-wrap items-end gap-1.5">
                    {boxes.map((v, i) => (
                      <div key={i} className="flex min-w-[2.25rem] flex-col items-center gap-0.5 rounded-lg bg-white px-2 py-1 ring-1 ring-zinc-100 dark:bg-zinc-900 dark:ring-zinc-700/70">
                        <code className={`font-mono text-sm leading-5 ${v === '*' ? 'text-zinc-400 dark:text-zinc-500' : 'text-blue-600 dark:text-blue-400'}`}>{v}</code>
                        <span className="text-[9px] leading-none text-zinc-400 dark:text-zinc-500">{CRON_FIELD_LABELS[i]}</span>
                      </div>
                    ))}
                  </div>
                )}

                <div className="mt-1.5 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-[11px]">
                  {error ? (
                    <span className="flex items-center gap-1 text-rose-500">
                      <Icon name="alert" size={12} strokeWidth={2.4} />
                      {error}
                    </span>
                  ) : kind === 'custom' ? (
                    <span className="text-zinc-400 dark:text-zinc-500">
                      例 <code className="font-mono">0 3 * * *</code>（每天 03:00）· <code className="font-mono">0 9 * * 1-5</code>（工作日 09:00）
                    </span>
                  ) : (
                    <span className="text-zinc-400 dark:text-zinc-500">标准 5 段 · 分 时 日 月 周</span>
                  )}
                </div>
              </div>
            </div>
          )}
        </div>

        {/* 下次运行读数 */}
        <aside className="shrink-0 border-t border-zinc-100 pt-4 xl:w-56 xl:border-l xl:border-t-0 xl:pl-6 xl:pt-1 dark:border-zinc-800">
          <div className="flex items-center gap-1.5 text-[10px] font-semibold uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">
            <span
              className={`h-1.5 w-1.5 rounded-full ${
                readout.tone === 'error'
                  ? 'bg-rose-500'
                  : readout.tone === 'muted'
                    ? 'bg-zinc-300 dark:bg-zinc-600'
                    : 'bg-emerald-500 shadow-[0_0_0_3px_rgba(16,185,129,0.16)]'
              }`}
            />
            下次运行
          </div>

          <div
            className={`mt-2 text-lg font-semibold leading-tight tabular-nums ${
              readout.tone === 'muted' ? 'text-zinc-400 dark:text-zinc-500' : 'text-zinc-900 dark:text-zinc-100'
            }`}
          >
            {readout.title}
          </div>
          <div
            className={`mt-0.5 text-xs ${
              readout.tone === 'error' ? 'text-rose-500' : readout.tone === 'ok' ? 'text-emerald-600 dark:text-emerald-400' : 'text-zinc-400 dark:text-zinc-500'
            }`}
          >
            {readout.hint}
          </div>

          {!disabled && !error && runs.length > 1 && (
            <div className="mt-4 border-t border-dashed border-zinc-200/80 pt-3 dark:border-zinc-700/60">
              <div className="text-[10px] font-medium uppercase tracking-[0.12em] text-zinc-400 dark:text-zinc-500">接下来</div>
              <ul className="mt-1.5 space-y-1">
                {runs.slice(1).map((t) => (
                  <li key={t} className="text-xs tabular-nums text-zinc-500 dark:text-zinc-400">
                    {fmtRun(t)}
                  </li>
                ))}
              </ul>
            </div>
          )}

          {calendar && <div className="mt-3 text-[11px] tabular-nums text-zinc-400 dark:text-zinc-500">{tzLabel}</div>}
        </aside>
      </div>
    </section>
  )
}
