import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api, fmtTime, fmtShort, shortDigest, SCAN_DONE_EVENT } from '../api/client'
import BentoCard from '../components/BentoCard'
import PageHeader from '../components/PageHeader'
import Spinner from '../components/Spinner'
import ErrorState from '../components/ErrorState'
import StatusBadge from '../components/StatusBadge'
import Switch from '../components/Switch'
import ConfirmDialog from '../components/ConfirmDialog'
import { useToast } from '../components/Toast'
import usePageSize from '../hooks/usePageSize'
import { BTN_SECONDARY, BTN_SOLID, DENSE_ROW, FIELD_BASE, ICON_BTN, INPUT_CLS, STATUS_ORDER } from '../components/ui'

// --- 列表排序 ---------------------------------------------------------------
// 默认「智能」：需要动作的排前面（有更新 → 未知 → 已是最新 → 缺失），
// 已忽略的镜像用户明确不关心，整组沉到最底。同组内按名称自然序，保证翻页稳定。
const SORT_OPTIONS = [
  { key: 'smart', label: '智能（有更新优先）' },
  { key: 'name', label: '名称 A→Z' },
  { key: 'updated', label: '最近更新' },
]
const SORT_STORAGE_KEY = 'vigil-container-sort'
const DEFAULT_SORT = 'smart'

const nameAsc = (a, b) => a.name.localeCompare(b.name, 'en', { numeric: true })

// 已忽略的镜像状态是冻结的，仍可能停在「有更新」，沉底以免长期占头部。
const sortRank = (c) => (c.image_info?.ignored ? 9 : STATUS_ORDER[c.image_info?.status] ?? 9)

// 没有更新记录的容器排在最后，而不是当成 1970 年。
function updatedAt(c) {
  const t = c.last_update?.started_at ? Date.parse(c.last_update.started_at) : NaN
  return Number.isFinite(t) ? t : 0
}

function compareContainers(a, b, sortBy) {
  if (sortBy === 'name') return nameAsc(a, b)
  if (sortBy === 'updated') return updatedAt(b) - updatedAt(a) || nameAsc(a, b)
  return sortRank(a) - sortRank(b) || nameAsc(a, b)
}

const STATE_LABELS = {
  running: '运行中',
  exited: '已停止',
  paused: '已暂停',
  created: '已创建',
  restarting: '重启中',
  dead: '异常',
  removed: '已移除',
  missing: '不存在',
}

const PENDING_TIMEOUT_MS = 180_000
const TAG_RE = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$/
const REF_RE = /^[A-Za-z0-9][A-Za-z0-9._\-/:@]*$/

// 拆分镜像引用：registry:5000/app:tag → { repo: 'registry:5000/app', tag: 'tag' }。
// 无显式 tag 时按 Docker 语义视为 latest。
function splitRef(ref) {
  const clean = (ref || '').trim()
  const at = clean.indexOf('@')
  const base = at >= 0 ? clean.slice(0, at) : clean
  const slash = base.lastIndexOf('/')
  const colon = base.lastIndexOf(':')
  if (colon > slash) return { repo: base.slice(0, colon), tag: base.slice(colon + 1) }
  return { repo: base, tag: 'latest' }
}

function buildTargetRef(c, mode, tag, full) {
  if (mode === 'ref') return (full || '').trim()
  return `${splitRef(c?.image).repo}:${(tag || '').trim() || 'latest'}`
}

function isValidTargetRef(ref, mode) {
  if (!ref) return false
  if (mode === 'ref') return REF_RE.test(ref) && !/[:/@.]$/.test(ref) && !ref.includes('//')
  return TAG_RE.test(ref.slice(ref.lastIndexOf(':') + 1))
}

const PAGE_ROW_HEIGHT = 50
const UPDATE_PREVIEW = 8

function StateBadge({ state }) {
  const tone =
    state === 'running'
      ? 'bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400'
      : state === 'missing'
        ? 'bg-amber-50 text-amber-600 dark:bg-amber-500/10 dark:text-amber-400'
        : 'bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400'
  return <span className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${tone}`}>{STATE_LABELS[state] || state}</span>
}

function statusLabel(status) {
  switch (status) {
    case 'success': return '成功'
    case 'failed': return '失败'
    case 'rolled-back': return '已回滚'
    case 'running': return '更新中'
    case 'skipped': return '已跳过'
    default: return status || '未知'
  }
}

function statusTone(status) {
  switch (status) {
    case 'success': return 'bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400'
    case 'failed': return 'bg-rose-50 text-rose-600 dark:bg-rose-500/10 dark:text-rose-400'
    case 'rolled-back': return 'bg-amber-50 text-amber-600 dark:bg-amber-500/10 dark:text-amber-400'
    case 'running': return 'bg-blue-50 text-blue-600 dark:bg-blue-500/10 dark:text-blue-400'
    default: return 'bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400'
  }
}

function targetsKey(obj) {
  return Object.keys(obj).sort().map((k) => `${k}:${obj[k]}`).join('|')
}

export default function Containers() {
  const toast = useToast()
  const navigate = useNavigate()
  const searchRef = useRef(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [data, setData] = useState(null)
  const [updates, setUpdates] = useState([])
  const [draft, setDraft] = useState({})
  const [saved, setSaved] = useState({})
  const [search, setSearch] = useState('')
  const [sortBy, setSortBy] = useState(() => {
    try {
      const saved = localStorage.getItem(SORT_STORAGE_KEY)
      return SORT_OPTIONS.some((o) => o.key === saved) ? saved : DEFAULT_SORT
    } catch {
      return DEFAULT_SORT
    }
  })
  const [page, setPage] = useState(1)
  const [saving, setSaving] = useState(false)
  const [updateTarget, setUpdateTarget] = useState(null) // 正在确认「立即更新」的容器
  const [updateMode, setUpdateMode] = useState('tag') // tag：只改标签；ref：完整镜像引用
  const [forcePull, setForcePull] = useState(false) // 忽略本地已有镜像，强制重新拉取并重建
  const [tagInput, setTagInput] = useState('')
  const [refInput, setRefInput] = useState('')
  const [pending, setPending] = useState(null) // { name, since }
  const [expanded, setExpanded] = useState('')
  const [batchMode, setBatchMode] = useState('notify')
  const [allUpdates, setAllUpdates] = useState(false)
  // 条数跟随视口高度：一屏内放下整页容器与分页条，不用滚动才能翻页。
  const pageSize = usePageSize({ rowHeight: PAGE_ROW_HEIGHT, chrome: 320, min: 5, max: 18, mobileScale: 1.75 })

  const load = useCallback(async (syncDraft = true) => {
    try {
      const [m, u] = await Promise.all([api.monitor(), api.containerUpdates(50)])
      setData(m)
      setUpdates(u.updates || [])
      if (syncDraft) {
        const next = {}
        for (const item of m.containers || []) {
          if (item.target) next[item.name] = item.mode || 'notify'
        }
        setSaved(next)
        setDraft(next)
      }
      setError('')
    } catch (e) {
      console.error('load containers failed', e)
      setError('容器列表加载失败，请检查 Docker 连接或稍后重试')
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { load() }, [load])

  // 扫描结束后自动刷新
  useEffect(() => {
    const onScanDone = () => load(false)
    window.addEventListener(SCAN_DONE_EVENT, onScanDone)
    return () => window.removeEventListener(SCAN_DONE_EVENT, onScanDone)
  }, [load])

  // 更新进行中时持续轮询，直到拿到终态记录才撤下进行中标记
  useEffect(() => {
    if (!pending && !data?.updating) return undefined
    const t = setInterval(() => load(false), 3000)
    return () => clearInterval(t)
  }, [pending, data?.updating, load])

  // 快捷键：/ 聚焦搜索，Esc 清空搜索（输入框除外）
  useEffect(() => {
    const onKey = (e) => {
      const tag = e.target?.tagName
      const typing = tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT'
      if (e.key === '/' && !typing) {
        e.preventDefault()
        searchRef.current?.focus()
      } else if (e.key === 'Escape' && !typing && search) {
        setSearch('')
        setPage(1)
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [search])

  const dirty = useMemo(() => targetsKey(draft) !== targetsKey(saved), [draft, saved])
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    const list = data?.containers || []
    const matched = !q ? list : list.filter((c) => c.name.toLowerCase().includes(q) || (c.image || '').toLowerCase().includes(q))
    return [...matched].sort((a, b) => compareContainers(a, b, sortBy))
  }, [data, search, sortBy])

  // 换排序方式时回到第一页，否则停在旧页码上会像「数据丢了」。
  const changeSort = (v) => {
    setSortBy(v)
    setPage(1)
    try {
      localStorage.setItem(SORT_STORAGE_KEY, v)
    } catch {
      // 隐私模式下写入失败不影响本次会话
    }
  }

  // 分页只切视图，不改 draft：翻页不会丢掉未保存的容器配置。
  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize))
  const currentPage = Math.min(page, totalPages)
  const pageItems = filtered.slice((currentPage - 1) * pageSize, currentPage * pageSize)
  const selectable = pageItems.filter((c) => !c.self && data?.docker_available !== false)
  const allSelected = selectable.length > 0 && selectable.every((c) => !!draft[c.name])

  useEffect(() => {
    if (page > totalPages) setPage(totalPages)
  }, [page, totalPages])

  // 进行中状态由更新记录驱动：拿到终态记录或超时才结束，避免 2 秒后误报完成。
  useEffect(() => {
    if (!pending) return
    const rec = updates.find(
      (u) => u.container_name === pending.name && new Date(u.started_at).getTime() >= pending.since - 5000,
    )
    if (rec && rec.status !== 'running') {
      const tone = rec.status === 'success' ? 'success' : rec.status === 'skipped' ? 'info' : 'error'
      // 跳过/失败必须带上原因：否则用户只看到「已跳过」，仍然不知道该怎么办。
      const detail = rec.error ? `${pending.name} 更新${statusLabel(rec.status)}：${rec.error}` : `${pending.name} 更新${statusLabel(rec.status)}`
      toast(tone, detail)
      setPending(null)
      return
    }
    if (Date.now() - pending.since > PENDING_TIMEOUT_MS) {
      toast('info', `${pending.name} 更新仍在后台进行，请稍后查看记录`)
      setPending(null)
    }
  }, [pending, updates, toast])

  const toggle = (name, on) => {
    setDraft((prev) => {
      const next = { ...prev }
      if (on) next[name] = 'notify'
      else delete next[name]
      return next
    })
  }

  const togglePage = (on) => {
    setDraft((prev) => {
      const next = { ...prev }
      for (const c of selectable) {
        if (on) next[c.name] = next[c.name] || 'notify'
        else delete next[c.name]
      }
      return next
    })
  }

  const setMode = (name, mode) => setDraft((prev) => ({ ...prev, [name]: mode }))

  const applyBatchMode = () => {
    const names = selectable.filter((c) => !!draft[c.name]).map((c) => c.name)
    if (names.length === 0) {
      toast('info', '请先勾选要设置的容器')
      return
    }
    setDraft((prev) => {
      const next = { ...prev }
      for (const name of names) next[name] = batchMode
      return next
    })
    toast('success', `已将 ${names.length} 个容器设为${batchMode === 'auto' ? '自动更新' : '仅通知'}`)
  }

  const save = async () => {
    setSaving(true)
    try {
      const targets = Object.keys(draft).sort().map((name) => ({ name, mode: draft[name] }))
      await api.saveContainerTargets(targets)
      setSaved({ ...draft })
      toast('success', '容器配置已保存，下次扫描生效')
      await load(false)
    } catch (e) {
      console.error('save container targets failed', e)
      toast('error', e?.message || '保存失败，请稍后重试')
    } finally {
      setSaving(false)
    }
  }

  const openUpdate = (c) => {
    const { tag } = splitRef(c.image)
    setUpdateTarget(c)
    setUpdateMode('tag')
    setTagInput(tag)
    setRefInput(c.image || '')
    setForcePull(false)
  }

  const targetRef = buildTargetRef(updateTarget, updateMode, tagInput, refInput)
  const refValid = isValidTargetRef(targetRef, updateMode)

  const startUpdate = async () => {
    const c = updateTarget
    if (!c || !refValid) return
    setUpdateTarget(null)
    setPending({ name: c.name, since: Date.now() })
    try {
      await api.updateContainer(c.name, targetRef, forcePull)
      toast('info', `${c.name} 已开始${forcePull ? '强制' : ''}更新到 ${targetRef}，完成后会在本页显示结果`)
      await load(false)
    } catch (e) {
      console.error('start container update failed', e)
      setPending(null)
      toast('error', e?.message || '启动更新失败，请确认没有扫描正在进行')
    }
  }

  if (loading) return <Spinner label="加载容器列表…" />
  if (error && !data) return <ErrorState message={error} onRetry={() => load()} />

  return (
    <div className="flex flex-col gap-3">
      <PageHeader
        title="容器"
        description="勾选用于自动更新配置；「立即更新」可指定镜像标签。按 / 聚焦搜索。"
        actions={
          <>
            <input
              ref={searchRef}
              type="search"
              value={search}
              onChange={(e) => { setSearch(e.target.value); setPage(1) }}
              placeholder="搜索容器名或镜像"
              aria-label="搜索容器名或镜像"
              className="w-32 rounded-lg border border-zinc-200 bg-zinc-50 px-2 py-1.5 text-xs outline-none focus:border-blue-500 sm:w-44 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100"
            />
            <button type="button" onClick={() => load(!dirty)} className={ICON_BTN}>刷新</button>
            <button type="button" onClick={save} disabled={saving || !dirty} className={BTN_SOLID}>
              {saving ? '…' : '保存配置'}
            </button>
          </>
        }
      />

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <div className="flex min-w-0 flex-col gap-3">
          {data?.docker_available === false && (
            <BentoCard span="wide" className="border-amber-200 bg-amber-50/60 dark:border-amber-500/20 dark:bg-amber-500/5">
              <div className="text-sm font-medium text-amber-700 dark:text-amber-300">未连接 Docker</div>
              <p className="mt-1 text-xs leading-relaxed text-amber-600/90 dark:text-amber-400/80">
                Vigil 需要挂载 /var/run/docker.sock 才能列举和重建容器。已保存的目标仍会保留，Docker 恢复后自动生效。
              </p>
            </BentoCard>
          )}

          <BentoCard span="wide">
            <div className="flex flex-wrap items-center gap-2">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-2">
                  <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">容器更新</h2>
                  {dirty && <span className="rounded-full bg-amber-50 px-2 py-0.5 text-[10px] font-semibold text-amber-600 dark:bg-amber-500/10 dark:text-amber-400">已修改</span>}
                  {(pending || data?.updating) && <span className="rounded-full bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-600 dark:bg-blue-500/10 dark:text-blue-400">更新中</span>}
                </div>
                <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">镜像状态与忽略设置请在「镜像」页管理。</p>
                {!data?.self_container && (
                  <p className="mt-1 text-[11px] text-amber-600 dark:text-amber-400">无法识别 Vigil 自身容器，自动更新已禁用（仅保留通知）。</p>
                )}
              </div>

              {/* 排序：默认智能（有更新优先），选择结果记在本地 */}
              <label className="inline-flex shrink-0 items-center gap-1.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                排序
                <select
                  value={sortBy}
                  onChange={(e) => changeSort(e.target.value)}
                  aria-label="容器排序方式"
                  className="rounded-md border border-zinc-200 bg-white px-1.5 py-1 text-xs text-zinc-700 outline-none focus:border-blue-500 dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200"
                >
                  {SORT_OPTIONS.map((o) => (
                    <option key={o.key} value={o.key}>{o.label}</option>
                  ))}
                </select>
              </label>
            </div>

            {/* 批量操作：全选当前页 + 批量模式，只在有可选容器时出现 */}
            {selectable.length > 0 && (
              <div className="mt-2 flex flex-wrap items-center gap-2 rounded-lg bg-zinc-50 px-2 py-1.5 text-xs dark:bg-zinc-800/60">
                <label className="inline-flex min-h-11 cursor-pointer items-center gap-1.5 px-1 sm:min-h-0">
                  <input
                    type="checkbox"
                    checked={allSelected}
                    onChange={(e) => togglePage(e.target.checked)}
                    aria-label="全选当前页容器"
                    className="h-4 w-4 rounded border-zinc-300 dark:border-zinc-600"
                  />
                  <span className="text-zinc-600 dark:text-zinc-300">全选本页</span>
                </label>
                <span className="text-zinc-500 dark:text-zinc-400">·</span>
                <select
                  value={batchMode}
                  onChange={(e) => setBatchMode(e.target.value)}
                  aria-label="批量设置更新模式"
                  className="rounded-md border border-zinc-200 bg-white px-1.5 py-1 text-xs dark:border-zinc-700 dark:bg-zinc-900 dark:text-zinc-200"
                >
                  <option value="notify">仅通知</option>
                  <option value="auto" disabled={!data?.self_container}>自动更新</option>
                </select>
                <button type="button" onClick={applyBatchMode} className={ICON_BTN}>应用到已选</button>
                <span className="ml-auto text-[11px] text-zinc-500 dark:text-zinc-400">
                  已选 {selectable.filter((c) => !!draft[c.name]).length} / {selectable.length}
                </span>
              </div>
            )}

            <div className="mt-2">
              {filtered.length === 0 ? (
                <div className="py-6 text-center">
                  <p className="text-sm font-medium text-zinc-600 dark:text-zinc-300">{data?.docker_available ? '没有匹配的容器' : 'Docker 容器列表不可用'}</p>
                  <p className="mt-1 text-xs text-zinc-500 dark:text-zinc-400">{data?.docker_available ? '换个关键词，或按 Esc 清空搜索。' : '确认 vigil 容器已挂载 Docker socket。'}</p>
                </div>
              ) : (
                pageItems.map((c) => {
                  const selected = !!draft[c.name]
                  const disabled = c.self || !data?.docker_available
                  const img = c.image_info
                  const isPending = pending?.name === c.name
                  const isExpanded = expanded === c.name
                  return (
                    <div key={c.name} className="border-t border-zinc-100 py-2 first:border-t-0 dark:border-zinc-800">
                      {/* 主行：窄屏两行，宽屏列对齐。操作始终可见，次要信息按需展开。 */}
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1.5">
                        <Switch size="sm" checked={selected} disabled={disabled} onChange={(v) => toggle(c.name, v)} label={`启用 ${c.name} 更新`} />

                        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-0.5">
                          <span className="truncate text-sm font-medium text-zinc-900 dark:text-zinc-100" title={c.name}>{c.name}</span>
                          {c.self && <span className="rounded-full bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-600 dark:bg-blue-500/10 dark:text-blue-400">Vigil 自身</span>}
                          <StateBadge state={c.state} />
                          {img && <StatusBadge status={img.status} />}
                          {img?.ignored && <span className="rounded-full bg-zinc-100 px-2 py-0.5 text-[10px] font-medium text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">已忽略</span>}
                          {isPending && <span className="rounded-full bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-600 dark:bg-blue-500/10 dark:text-blue-400">更新中…</span>}
                        </div>

                        <div className="flex w-full shrink-0 items-center justify-end gap-1.5 sm:w-auto">
                          {selected && (
                            <div className="flex rounded-lg bg-zinc-100 p-0.5 dark:bg-zinc-800" role="group" aria-label={`${c.name} 更新模式`}>
                              {[{ key: 'notify', label: '仅通知' }, { key: 'auto', label: '自动更新' }].map((m) => (
                                <button
                                  key={m.key}
                                  type="button"
                                  onClick={() => setMode(c.name, m.key)}
                                  aria-pressed={draft[c.name] === m.key}
                                  disabled={m.key === 'auto' && !data?.self_container}
                                  className={`rounded-md px-2 py-1 text-[11px] font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40 ${draft[c.name] === m.key ? 'bg-white text-zinc-900 dark:bg-zinc-700 dark:text-white' : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'}`}
                                >
                                  {m.label}
                                </button>
                              ))}
                            </div>
                          )}
                          <button
                            type="button"
                            onClick={() => setExpanded(isExpanded ? '' : c.name)}
                            aria-expanded={isExpanded}
                            className={ICON_BTN}
                          >
                            {isExpanded ? '收起' : '详情'}
                          </button>
                          <button
                            type="button"
                            onClick={() => openUpdate(c)}
                            disabled={disabled || c.state !== 'running' || !!isPending}
                            className={BTN_SOLID}
                          >
                            {isPending ? '更新中…' : '立即更新'}
                          </button>
                        </div>
                      </div>

                      {/* 次要信息：展开后显示，避免主行出现 6+ 决策点 */}
                      {isExpanded && (
                        <div className="mt-1.5 space-y-0.5 border-l-2 border-zinc-100 pl-2.5 text-[11px] text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
                          <div className="break-all">镜像：{c.image || '未知'} · {c.status || '—'}</div>
                          {img && (
                            <>
                              <div>本地 {shortDigest(img.local_digest)} → 远端 {shortDigest(img.remote_digest)}</div>
                              <div>扫描于 {img.last_check ? fmtShort(img.last_check) : '从未'}</div>
                            </>
                          )}
                          {c.last_update && <div>最近一次：{statusLabel(c.last_update.status)} · {fmtTime(c.last_update.started_at)}</div>}
                          {img && (
                            <button
                              type="button"
                              onClick={() => navigate('/compare?id=' + img.id)}
                              className="text-blue-600 hover:underline dark:text-blue-400"
                            >
                              查看版本详情 →
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  )
                })
              )}
            </div>

            {filtered.length > pageSize && (
              <div className="mt-3 flex flex-wrap items-center justify-between gap-3 border-t border-zinc-100 pt-3 dark:border-zinc-800">
                <span className="text-xs text-zinc-500 dark:text-zinc-400">
                  共 {filtered.length} 个容器 · 第 {currentPage} / {totalPages} 页
                </span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setPage(Math.max(1, currentPage - 1))}
                    disabled={currentPage <= 1}
                    className={BTN_SECONDARY}
                    aria-label="上一页"
                  >
                    上一页
                  </button>
                  <button
                    type="button"
                    onClick={() => setPage(Math.min(totalPages, currentPage + 1))}
                    disabled={currentPage >= totalPages}
                    className={BTN_SECONDARY}
                    aria-label="下一页"
                  >
                    下一页
                  </button>
                </div>
              </div>
            )}
          </BentoCard>
        </div>

        <div className="flex min-w-0 flex-col gap-3">
          <BentoCard span="wide">
            <div className="flex items-center justify-between gap-3">
              <div>
                <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">更新记录</h2>
                <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">最近 50 次容器更新；仅通知模式不会产生记录，命中安全跳过条件会记一条「已跳过」并给出原因。</p>
              </div>
              <span className="text-xs text-zinc-500 dark:text-zinc-400">{updates.length} 条</span>
            </div>
            {updates.length === 0 ? (
              <div className="py-6 text-center text-sm text-zinc-500 dark:text-zinc-400">还没有容器更新记录。</div>
            ) : (
              <div className="mt-1">
                {(allUpdates ? updates : updates.slice(0, UPDATE_PREVIEW)).map((u) => (
                  <div key={u.id} className={`${DENSE_ROW} flex-wrap gap-y-1 py-2`}>
                    <span className={`shrink-0 rounded-full px-2 py-0.5 text-[10px] font-semibold ${statusTone(u.status)}`}>{statusLabel(u.status)}</span>
                    <span className="text-sm font-medium text-zinc-800 dark:text-zinc-200">{u.container_name}</span>
                    <span className="min-w-0 truncate text-xs text-zinc-500 dark:text-zinc-400">{u.image_ref || '—'}</span>
                    <span className="ml-auto shrink-0 text-[11px] tabular-nums text-zinc-500 dark:text-zinc-400">{fmtTime(u.started_at)}</span>
                    <span className="w-full truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                      旧 {shortDigest(u.old_digest)} → 新 {shortDigest(u.new_digest)}{u.finished_at ? ` · 完成 ${fmtTime(u.finished_at)}` : ''}
                    </span>
                    {u.error && (
                      <p className="w-full truncate text-[11px] text-rose-500 dark:text-rose-400" title={u.error}>{u.error}</p>
                    )}
                  </div>
                ))}
                {updates.length > UPDATE_PREVIEW && (
                  <button
                    type="button"
                    onClick={() => setAllUpdates((v) => !v)}
                    className="mt-2 w-full rounded-lg border border-zinc-200 py-1.5 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
                  >
                    {allUpdates ? '收起' : `展开全部 ${updates.length} 条`}
                  </button>
                )}
              </div>
            )}
          </BentoCard>

          <details className="rounded-xl border border-zinc-200 bg-white px-3 py-2 text-xs text-zinc-500 dark:border-zinc-800 dark:bg-zinc-900 dark:text-zinc-400">
            <summary className="cursor-pointer font-medium text-zinc-600 dark:text-zinc-300">安全说明（点击展开）</summary>
            <ul className="mt-2 space-y-1 leading-relaxed">
              <li>· 自动更新会停止旧容器并用原配置重建，期间服务会短暂中断。</li>
              <li>· 新建、启动或健康检查失败时会删除新容器并恢复旧容器；仍失败会推送告警。</li>
              <li>· 容器显式固定了静态 IP 时，会先断网释放地址再重建，成功/回滚后自动接回原地址；地址被抢占时回退动态 IP 并记录。</li>
              <li>· 重建时只删除「由本次更新创建」的同名容器（带所有权标签），不会误删你手工创建的同名容器。</li>
              <li>· 无健康检查的容器会多观察 10 秒，确认没有崩溃重启才算成功；失败时记录里会带上新容器最后几行日志。</li>
              <li>· 设置 <code>AutoRemove=true</code> 或共享其它容器网络/进程/IPC 命名空间的容器无法安全重建，会跳过并记录原因。</li>
              <li>· 旧镜像清理默认关闭，可在<Link to="/settings" className="mx-1 text-blue-600 hover:underline dark:text-blue-400">设置</Link>中开启。</li>
              <li>· Docker socket 具备宿主机 root 等价权限，请仅在内网可信环境使用。</li>
            </ul>
          </details>
        </div>
      </div>

      <ConfirmDialog
        open={!!updateTarget}
        title={`更新 ${updateTarget?.name || ''}`}
        description="会拉取指定镜像、停止并重建该容器，期间服务短暂中断；成功后容器改用该引用，失败自动回滚。"
        confirmText="开始更新"
        confirmDisabled={!refValid}
        danger
        onCancel={() => setUpdateTarget(null)}
        onConfirm={startUpdate}
      >
        <div className="mt-4 space-y-2">
          <div className="flex items-baseline justify-between gap-3 text-xs">
            <span className="shrink-0 text-zinc-500 dark:text-zinc-400">当前引用</span>
            <span className="truncate font-mono text-zinc-700 dark:text-zinc-300" title={updateTarget?.image}>
              {updateTarget?.image || '未知'}
            </span>
          </div>

          {updateMode === 'tag' ? (
            <>
              <label htmlFor="update-tag" className="block text-xs font-medium text-zinc-600 dark:text-zinc-300">
                目标标签
              </label>
              <div className="flex items-stretch gap-1.5">
                <span
                  className="flex max-w-[55%] shrink-0 items-center rounded-lg bg-zinc-100 px-2 font-mono text-xs text-zinc-600 dark:bg-zinc-800 dark:text-zinc-300"
                  title={splitRef(updateTarget?.image).repo}
                >
                  <span className="truncate">{splitRef(updateTarget?.image).repo}:</span>
                </span>
                <input
                  id="update-tag"
                  value={tagInput}
                  onChange={(e) => setTagInput(e.target.value)}
                  placeholder="1.27"
                  autoComplete="off"
                  spellCheck={false}
                  aria-invalid={!refValid}
                  className={`${FIELD_BASE} min-w-0 flex-1 font-mono`}
                />
              </div>
              <p className="text-[11px] text-zinc-500 dark:text-zinc-400">示例 1.27 / alpine；留空按 latest 处理。</p>
            </>
          ) : (
            <>
              <label htmlFor="update-ref" className="block text-xs font-medium text-zinc-600 dark:text-zinc-300">
                完整镜像引用
              </label>
              <input
                id="update-ref"
                value={refInput}
                onChange={(e) => setRefInput(e.target.value)}
                placeholder="ghcr.io/org/app:v2"
                autoComplete="off"
                spellCheck={false}
                aria-invalid={!refValid}
                className={`${INPUT_CLS} font-mono`}
              />
            </>
          )}

          {!refValid && (
            <p className="text-[11px] text-rose-500 dark:text-rose-400">
              {updateMode === 'tag' ? '标签只能包含字母、数字、点、下划线与短横线' : '请填写合法的镜像引用'}
            </p>
          )}

          <label className="flex cursor-pointer items-start gap-2 rounded-lg border border-zinc-200 bg-zinc-50/60 px-2.5 py-2 transition-colors hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800/40 dark:hover:bg-zinc-800/70">
            <input
              type="checkbox"
              checked={forcePull}
              onChange={(e) => setForcePull(e.target.checked)}
              className="mt-0.5 h-4 w-4 shrink-0 rounded border-zinc-300 dark:border-zinc-600"
            />
            <span className="min-w-0">
              <span className="block text-xs font-medium text-zinc-700 dark:text-zinc-300">强制拉取镜像</span>
              <span className="mt-0.5 block text-[11px] leading-relaxed text-zinc-500 dark:text-zinc-400">
                忽略服务器已存在的镜像，重新拉取一次；镜像未变化时仍会重建容器。
              </span>
            </span>
          </label>

          <div className="flex items-center justify-between gap-2 pt-0.5">
            <button
              type="button"
              onClick={() => setUpdateMode((m) => (m === 'tag' ? 'ref' : 'tag'))}
              className="shrink-0 text-[11px] text-blue-600 hover:underline dark:text-blue-400"
            >
              {updateMode === 'tag' ? '改用完整镜像引用' : '只改标签'}
            </button>
            <span className="min-w-0 truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400" title={targetRef}>
              将拉取 {targetRef || '—'}
            </span>
          </div>
        </div>
      </ConfirmDialog>
    </div>
  )
}
