import { useEffect, useState } from 'react'
import { api } from '../api/client'
import PageHeader from '../components/PageHeader'
import Spinner from '../components/Spinner'
import ErrorState from '../components/ErrorState'
import Switch from '../components/Switch'
import ChannelManager from '../components/ChannelManager'
import MCPKeyManager from '../components/MCPKeyManager'
import { useToast } from '../components/Toast'
import Icon from '../components/Icon'
import { INPUT_CLS, INPUT_ERR_CLS } from '../components/ui'

// 间隔单位与秒数的换算（展示层概念，落库仍是秒）
const INTERVAL_UNITS = [
  { label: '秒', sec: 1 },
  { label: '分钟', sec: 60 },
  { label: '小时', sec: 3600 },
  { label: '天', sec: 86400 },
]

// 常用间隔直接给预设，避免每次都要填数字 + 选单位。
const INTERVAL_PRESETS = [
  { label: '15 分钟', sec: 900 },
  { label: '1 小时', sec: 3600 },
  { label: '6 小时', sec: 21600 },
  { label: '12 小时', sec: 43200 },
  { label: '24 小时', sec: 86400 },
  { label: '关闭', sec: 0 },
]

const TABS = [
  { key: 'basic', label: '基础' },
  { key: 'channels', label: '通知渠道' },
  { key: 'mcp', label: 'MCP 接入' },
]

function splitInterval(sec) {
  sec = Math.max(0, sec || 0)
  for (const u of [...INTERVAL_UNITS].reverse()) {
    if (sec > 0 && sec % u.sec === 0) return { v: sec / u.sec, unit: u.sec }
  }
  return { v: sec, unit: 1 }
}

function humanInterval(sec) {
  const s = splitInterval(sec)
  const u = INTERVAL_UNITS.find((x) => x.sec === s.unit)
  return `${s.v} ${u.label}`
}

const HOUR_GROUPS = [
  { label: '凌晨', start: 0, end: 5 },
  { label: '早晨', start: 6, end: 11 },
  { label: '下午', start: 12, end: 17 },
  { label: '晚上', start: 18, end: 23 },
]

const pad2 = (n) => String(n).padStart(2, '0')

function parseDailyTime(s) {
  const m = /^(\d{1,2}):(\d{1,2})$/.exec(s || '')
  if (!m) return null
  const h = Number(m[1])
  const min = Number(m[2])
  if (h < 0 || h > 23 || min < 0 || min > 59) return null
  return { hour: h, minute: min }
}

const SCAN_KEYS = ['scan_mode', 'scan_daily_time', 'scan_interval']
const DEMO_KEYS = ['disable_default_watch']
const CLEANUP_KEYS = ['auto_update_cleanup']
const REGISTRY_INSECURE_KEYS = ['registry_insecure']
const REGISTRY_MIRROR_KEYS = ['registry_mirror']

const MIRROR_RE = /^[a-zA-Z0-9][a-zA-Z0-9.-]*(:\d{1,5})?$/

// 紧凑输入框：自带内边距，配合固定高度使用（FIELD_BASE 的 py-2.5 会撑破 h-9）
const COMPACT_FIELD =
  'rounded-lg border border-zinc-200 bg-zinc-50 px-2 text-sm text-zinc-900 outline-none transition-colors focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100'

function TimeSelect({ value, onChange }) {
  const t = parseDailyTime(value) || { hour: 0, minute: 0 }
  const pick = (part, v) =>
    onChange(`${pad2(part === 'hour' ? v : t.hour)}:${pad2(part === 'minute' ? v : t.minute)}`)
  return (
    <div className="flex flex-wrap items-center gap-2">
      <div className="inline-flex items-center gap-0.5 rounded-lg border border-zinc-200 bg-zinc-50 py-1 pl-2 pr-1 dark:border-zinc-700 dark:bg-zinc-800">
        <svg className="mr-0.5 h-3.5 w-3.5 shrink-0 text-zinc-500 dark:text-zinc-400" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" />
        </svg>
        <select aria-label="小时" value={t.hour} onChange={(e) => pick('hour', Number(e.target.value))} className="w-12 cursor-pointer bg-transparent py-1 text-center text-sm font-medium tabular-nums text-zinc-900 outline-none dark:text-zinc-100">
          {HOUR_GROUPS.map((g) => (
            <optgroup key={g.label} label={g.label}>
              {Array.from({ length: g.end - g.start + 1 }, (_, i) => g.start + i).map((h) => (
                <option key={h} value={h}>{pad2(h)}</option>
              ))}
            </optgroup>
          ))}
        </select>
        <span className="select-none pb-0.5 text-sm font-semibold text-zinc-500 dark:text-zinc-400">:</span>
        <select aria-label="分钟" value={t.minute} onChange={(e) => pick('minute', Number(e.target.value))} className="w-12 cursor-pointer bg-transparent py-1 text-center text-sm font-medium tabular-nums text-zinc-900 outline-none dark:text-zinc-100">
          {Array.from({ length: 60 }, (_, i) => (
            <option key={i} value={i}>{pad2(i)}</option>
          ))}
        </select>
      </div>
      <span className="text-xs text-zinc-500 dark:text-zinc-400">服务器本地时区</span>
    </div>
  )
}

function Card({ title, hint, right, children }) {
  return (
    <section className="overflow-hidden rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900">
      <header className="flex items-center justify-between gap-3 border-b border-zinc-100 px-3 py-2 dark:border-zinc-800">
        <div className="min-w-0">
          <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">{title}</h2>
          {hint && <p className="mt-0.5 truncate text-xs text-zinc-500 dark:text-zinc-400">{hint}</p>}
        </div>
        <span className="flex shrink-0 items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400">{right}</span>
      </header>
      {children}
    </section>
  )
}

function Row({ title, hint, children }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-t border-zinc-100 px-3 py-2.5 first:border-t-0 dark:border-zinc-800">
      <div className="min-w-0">
        <div className="text-sm font-medium text-zinc-900 dark:text-zinc-100">{title}</div>
        {hint && <p className="mt-0.5 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">{hint}</p>}
      </div>
      <div className="shrink-0">{children}</div>
    </div>
  )
}

function DirtyDot({ show }) {
  if (!show) return null
  return (
    <span className="flex items-center gap-1 text-[11px] font-medium text-amber-600 dark:text-amber-400">
      <span className="h-1.5 w-1.5 rounded-full bg-amber-500" aria-hidden="true" />
      未保存
    </span>
  )
}

export default function Settings() {
  const toast = useToast()
  const [form, setForm] = useState(null)
  const [saved, setSaved] = useState(null)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [intervalDraft, setIntervalDraft] = useState({ v: 1, unit: 3600 })
  const [planError, setPlanError] = useState('')
  const [mirrorError, setMirrorError] = useState('')
  const [tab, setTab] = useState('basic')
  const [customOpen, setCustomOpen] = useState(false)

  const syncDraft = (sec) => setIntervalDraft(splitInterval(sec))

  const loadSettings = async () => {
    setLoading(true)
    try {
      const s = await api.settings()
      setForm(s)
      setSaved(s)
      syncDraft(s.scan_interval)
      setPlanError('')
      setMirrorError('')
    } catch {
      setForm(null)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { loadSettings() }, [])

  const update = (patch) => setForm((f) => ({ ...f, ...patch }))
  const dirty = !!form && !!saved && JSON.stringify(form) !== JSON.stringify(saved)
  const changed = (keys) => !!form && !!saved && keys.some((k) => form[k] !== saved[k])

  // 有未保存改动时离开/刷新给出原生确认
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (e) => { e.preventDefault(); e.returnValue = '' }
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  const discard = () => {
    setForm(saved)
    syncDraft(saved.scan_interval)
    setPlanError('')
    setMirrorError('')
    toast('info', '已放弃未保存的更改')
  }

  const validate = () => {
    let ok = true
    if ((form.scan_mode || 'interval') === 'interval' && form.scan_interval > 0 && form.scan_interval < 30) {
      setPlanError('自动扫描间隔至少 30 秒（选「关闭」可停用）')
      ok = false
    } else {
      setPlanError('')
    }
    const mirror = (form.registry_mirror || '').trim()
    if (mirror && !MIRROR_RE.test(mirror)) {
      setMirrorError('格式应为主机名或 host:port，如 mirror.example.com:5000')
      ok = false
    } else {
      setMirrorError('')
    }
    return ok
  }

  const save = async () => {
    if (!validate()) { toast('error', '请先修正标红的配置项'); return }
    setSaving(true)
    try {
      const s = await api.saveSettings(form)
      setForm(s)
      setSaved(s)
      syncDraft(s.scan_interval)
      toast('success', '设置已保存，扫描计划立即生效')
    } catch (e) {
      toast('error', e?.message || '保存失败，请检查填写内容后重试')
    } finally {
      setSaving(false)
    }
  }

  if (loading) return <Spinner label="加载设置…" />
  if (!form) return <ErrorState message="设置加载失败" onRetry={loadSettings} />

  const intervalMode = (form.scan_mode || 'interval') === 'interval'
  const planSummary = intervalMode
    ? form.scan_interval > 0 ? `每 ${humanInterval(form.scan_interval)}` : '已关闭自动扫描'
    : `每天 ${form.scan_daily_time || '--:--'}`
  const isPreset = INTERVAL_PRESETS.some((p) => p.sec === form.scan_interval)
  const showCustom = customOpen || !isPreset

  return (
    <div className={`flex flex-col gap-3 ${dirty ? 'pb-12' : ''}`}>
      <PageHeader title="设置" description="改动即时校验，保存后生效。" />

      {/* 顶层只分三类：基础参数 / 通知渠道 / MCP 接入 */}
      <div className="inline-flex self-start gap-0.5 overflow-x-auto rounded-xl border border-zinc-200 bg-zinc-100 p-0.5 dark:border-zinc-800 dark:bg-zinc-800">
        {TABS.map((t) => (
          <button
            key={t.key}
            type="button"
            onClick={() => setTab(t.key)}
            aria-pressed={tab === t.key}
            className={`h-9 shrink-0 rounded-lg px-3.5 text-xs font-medium transition-colors ${tab === t.key ? 'bg-white text-zinc-900 shadow-sm dark:bg-zinc-900 dark:text-zinc-100' : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'}`}
          >
            {t.label}
            {t.key === 'basic' && dirty && <span className="ml-1.5 inline-block h-1.5 w-1.5 rounded-full bg-amber-500 align-middle" />}
          </button>
        ))}
      </div>

      {tab === 'basic' && (
        <div className="flex flex-col gap-3">
          <Card title="扫描计划" hint="决定多久检查一次镜像远端摘要" right={<DirtyDot show={changed(SCAN_KEYS)} />}>
            <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3 py-2.5">
              <span className="text-sm font-medium text-zinc-900 dark:text-zinc-100">扫描方式</span>
              <div className="flex rounded-lg bg-zinc-100 p-0.5 dark:bg-zinc-800" role="group" aria-label="扫描方式">
                {[{ key: 'interval', label: '间隔扫描' }, { key: 'daily', label: '每天定时' }].map((m) => (
                  <button
                    key={m.key}
                    type="button"
                    aria-pressed={intervalMode === (m.key === 'interval')}
                    onClick={() => update({ scan_mode: m.key, scan_daily_time: m.key === 'daily' && !parseDailyTime(form.scan_daily_time) ? '00:00' : form.scan_daily_time })}
                    className={`rounded-md px-2.5 py-1 text-[11px] font-medium transition-colors ${intervalMode === (m.key === 'interval') ? 'bg-white text-zinc-900 dark:bg-zinc-700 dark:text-white' : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'}`}
                  >
                    {m.label}
                  </button>
                ))}
              </div>
            </div>

            <div className="border-t border-zinc-100 px-3 py-2.5 dark:border-zinc-800">
              {!intervalMode ? (
                <TimeSelect value={form.scan_daily_time} onChange={(v) => update({ scan_daily_time: v })} />
              ) : (
                <div className="flex flex-wrap items-center gap-1.5">
                  {INTERVAL_PRESETS.map((p) => {
                    const active = !showCustom && form.scan_interval === p.sec
                    return (
                      <button
                        key={p.sec}
                        type="button"
                        aria-pressed={active}
                        onClick={() => {
                          setCustomOpen(false)
                          syncDraft(p.sec)
                          update({ scan_interval: p.sec })
                          if (planError) setPlanError('')
                        }}
                        className={`h-8 rounded-lg border px-2.5 text-xs font-medium transition-colors ${active ? 'border-zinc-900 bg-zinc-900 text-white dark:border-white dark:bg-white dark:text-zinc-900' : 'border-zinc-200 text-zinc-600 hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800'}`}
                      >
                        {p.label}
                      </button>
                    )
                  })}
                  <button
                    type="button"
                    aria-pressed={showCustom}
                    onClick={() => setCustomOpen(true)}
                    className={`h-8 rounded-lg border px-2.5 text-xs font-medium transition-colors ${showCustom ? 'border-zinc-900 bg-zinc-900 text-white dark:border-white dark:bg-white dark:text-zinc-900' : 'border-dashed border-zinc-300 text-zinc-600 hover:bg-zinc-50 dark:border-zinc-600 dark:text-zinc-300 dark:hover:bg-zinc-800'}`}
                  >
                    自定义
                  </button>
                  <span className="ml-auto text-xs text-zinc-500 dark:text-zinc-400">{planSummary}</span>
                </div>
              )}

              {intervalMode && showCustom && (
                <div className="mt-2 flex flex-wrap items-center gap-2">
                  <input
                    type="number"
                    min="0"
                    step="1"
                    aria-label="扫描间隔"
                    value={intervalDraft.v}
                    onChange={(e) => {
                      const v = Math.max(0, parseInt(e.target.value, 10) || 0)
                      setIntervalDraft((d) => ({ ...d, v }))
                      update({ scan_interval: v * intervalDraft.unit })
                      if (planError) setPlanError('')
                    }}
                    className={`${COMPACT_FIELD} h-9 w-20 text-right tabular-nums ${planError ? INPUT_ERR_CLS : ''}`}
                  />
                  <select
                    aria-label="间隔单位"
                    value={intervalDraft.unit}
                    onChange={(e) => {
                      const u = Number(e.target.value)
                      const total = intervalDraft.v * intervalDraft.unit
                      const v = Math.round(total / u)
                      setIntervalDraft({ v, unit: u })
                      update({ scan_interval: v * u })
                      if (planError) setPlanError('')
                    }}
                    className={`${COMPACT_FIELD} h-9 w-24 cursor-pointer ${planError ? INPUT_ERR_CLS : ''}`}
                  >
                    {INTERVAL_UNITS.map((u) => (<option key={u.sec} value={u.sec}>{u.label}</option>))}
                  </select>
                  <span className="text-xs text-zinc-500 dark:text-zinc-400">填 0 关闭；启用时最小 30 秒</span>
                </div>
              )}

              {planError && (
                <p className="mt-1.5 flex items-center gap-1.5 text-xs text-rose-500">
                  <Icon name="alert" size={13} strokeWidth={2.4} />
                  {planError}
                </p>
              )}
            </div>
          </Card>

          <Card title="容器更新" hint="重建成功后是否清理被替换的旧镜像" right={<DirtyDot show={changed(CLEANUP_KEYS) || changed(DEMO_KEYS)} />}>
            <Row title="清理旧镜像" hint="仍被其它 tag 引用的镜像会保留">
              <Switch checked={form.auto_update_cleanup} onChange={(v) => update({ auto_update_cleanup: v })} label="切换旧镜像清理" />
            </Row>
            <Row title="演示镜像列表" hint="关闭内置 nginx / redis / postgres 等演示项">
              <Switch checked={form.disable_default_watch} onChange={(v) => update({ disable_default_watch: v })} label="切换演示镜像列表" />
            </Row>
            <p className="border-t border-zinc-100 px-3 py-2 text-xs text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
              具体更新哪些容器在「容器」页勾选。
            </p>
          </Card>

          <Card title="注册表" hint="私有仓库与镜像加速" right={<DirtyDot show={changed(REGISTRY_INSECURE_KEYS) || changed(REGISTRY_MIRROR_KEYS)} />}>
            <Row title="HTTP 注册表" hint="允许向 http 私有注册表发起请求">
              <Switch checked={form.registry_insecure} onChange={(v) => update({ registry_insecure: v })} label="切换 HTTP 注册表" />
            </Row>
            <div className="border-t border-zinc-100 px-3 py-2.5 dark:border-zinc-800">
              <label htmlFor="registry-mirror" className="text-sm font-medium text-zinc-900 dark:text-zinc-100">镜像主机</label>
              <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">非空时所有请求改发往该主机（加速或私有仓库）；留空不使用。</p>
              <input
                id="registry-mirror"
                type="text"
                placeholder="mirror.example.com 或 localhost:5000"
                aria-invalid={!!mirrorError}
                value={form.registry_mirror ?? ''}
                onChange={(e) => { update({ registry_mirror: e.target.value }); if (mirrorError) setMirrorError('') }}
                className={`mt-2 ${INPUT_CLS} ${mirrorError ? INPUT_ERR_CLS : ''}`}
              />
              {mirrorError && (
                <p className="mt-1.5 flex items-center gap-1.5 text-xs text-rose-500">
                  <Icon name="alert" size={13} strokeWidth={2.4} />
                  {mirrorError}
                </p>
              )}
            </div>
          </Card>
        </div>
      )}

      {/* 渠道与 MCP 各自独立保存，直接复用其卡片，避免嵌套卡片与重复标题 */}
      {tab === 'channels' && <ChannelManager />}

      {tab === 'mcp' && <MCPKeyManager />}

      {/* 只在有改动时出现，避免常驻占一屏 */}
      {dirty && (
        <div className="sticky bottom-0 z-10 flex flex-wrap items-center gap-2 rounded-xl border border-amber-200 bg-white px-3 py-2 shadow-sm dark:border-amber-500/30 dark:bg-zinc-900">
          <span className="text-xs font-medium text-amber-600 dark:text-amber-400">有未保存的更改</span>
          <div className="ml-auto flex items-center gap-2">
            <button
              type="button"
              onClick={discard}
              disabled={saving}
              className="h-9 rounded-lg border border-zinc-200 px-3 text-xs font-medium text-zinc-700 transition-colors hover:bg-zinc-50 disabled:opacity-60 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
            >
              放弃
            </button>
            <button
              type="button"
              onClick={save}
              disabled={saving}
              className="h-9 rounded-lg bg-zinc-900 px-4 text-xs font-semibold text-white transition-colors hover:bg-zinc-700 disabled:cursor-not-allowed disabled:opacity-60 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200"
            >
              {saving ? '保存中…' : '保存设置'}
            </button>
          </div>
        </div>
      )}
    </div>
  )
}
