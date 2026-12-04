import { useEffect, useState } from 'react'
import { api } from '../api/client'
import PageHeader from '../components/PageHeader'
import Spinner from '../components/Spinner'
import ErrorState from '../components/ErrorState'
import Switch from '../components/Switch'
import ChannelManager from '../components/ChannelManager'
import MCPKeyManager from '../components/MCPKeyManager'
import ScanScheduleCard from '../components/ScanScheduleCard'
import { useToast } from '../components/Toast'
import Icon from '../components/Icon'
import { INPUT_CLS, INPUT_ERR_CLS } from '../components/ui'

const TABS = [
  { key: 'basic', label: '基础' },
  { key: 'channels', label: '通知渠道' },
  { key: 'mcp', label: 'MCP 接入' },
]

const SCAN_KEYS = ['scan_mode', 'scan_daily_time', 'scan_interval', 'scan_cron']
const DEMO_KEYS = ['disable_default_watch']
const CLEANUP_KEYS = ['auto_update_cleanup']
const REGISTRY_INSECURE_KEYS = ['registry_insecure']
const REGISTRY_MIRROR_KEYS = ['registry_mirror']

const MIRROR_RE = /^[a-zA-Z0-9][a-zA-Z0-9.-]*(:\d{1,5})?$/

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
  const [planValid, setPlanValid] = useState(true) // 由扫描计划卡回传，保存前拦截非法 Cron
  const [planResetToken, setPlanResetToken] = useState(0) // 递增让卡片按服务器值重新归类预设
  const [mirrorError, setMirrorError] = useState('')
  const [tab, setTab] = useState('basic')

  const loadSettings = async () => {
    setLoading(true)
    try {
      const s = await api.settings()
      setForm(s)
      setSaved(s)
      setPlanResetToken((t) => t + 1)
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
    setPlanResetToken((t) => t + 1)
    setMirrorError('')
    toast('info', '已放弃未保存的更改')
  }

  const validate = () => {
    let ok = true
    if (!planValid) {
      // 错误提示可能位于「基础」页之外的手写 Cron 区域，保存被拦截时切回该页
      setTab('basic')
      ok = false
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
      setPlanResetToken((t) => t + 1)
      toast('success', '设置已保存，扫描计划立即生效')
    } catch (e) {
      toast('error', e?.message || '保存失败，请检查填写内容后重试')
    } finally {
      setSaving(false)
    }
  }

  if (loading) return <Spinner label="加载设置…" />
  if (!form) return <ErrorState message="设置加载失败" onRetry={loadSettings} />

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
          <ScanScheduleCard
            form={form}
            onChange={update}
            dirty={changed(SCAN_KEYS)}
            resetToken={planResetToken}
            onValidityChange={setPlanValid}
          />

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
