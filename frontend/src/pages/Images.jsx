import { useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, fmtShort, modeLabel, shortDigest, SCAN_DONE_EVENT } from '../api/client'
import PageHeader from '../components/PageHeader'
import StatusBadge from '../components/StatusBadge'
import Spinner from '../components/Spinner'
import Pagination from '../components/Pagination'
import ConfirmDialog from '../components/ConfirmDialog'
import ErrorState from '../components/ErrorState'
import { useToast } from '../components/Toast'
import usePageSize from '../hooks/usePageSize'
import { BTN_SUCCESS_TEXT, DENSE_ROW, ICON_BTN, STATUS_ORDER } from '../components/ui'

const OVERVIEW = [
  { label: '有更新', key: 'update-available', dot: 'bg-amber-500' },
  { label: '最新', key: 'up-to-date', dot: 'bg-emerald-500' },
  { label: '未知', key: 'unknown', dot: 'bg-zinc-400 dark:bg-zinc-500' },
  { label: '缺失', key: 'stale', dot: 'bg-rose-500' },
  {
    label: '已忽略', key: 'ignored', dot: 'bg-zinc-300 dark:bg-zinc-600',
    count: (list) => list.reduce((n, i) => n + (i.ignored ? 1 : 0), 0),
  },
]

const PAGE_ROW_HEIGHT = 58

export default function Images() {
  const navigate = useNavigate()
  const toast = useToast()
  const [images, setImages] = useState([])
  const [loading, setLoading] = useState(true)
  const [filter, setFilter] = useState('')
  const [query, setQuery] = useState('')
  const [page, setPage] = useState(1)
  const [newRef, setNewRef] = useState('')
  const [adding, setAdding] = useState(false)
  const [loadError, setLoadError] = useState(false)
  const [confirmId, setConfirmId] = useState(null)
  const listRef = useRef(null)
  // 条数由视口高度决定：一屏放下整页列表 + 分页条，不靠滚动翻页。
  const pageSize = usePageSize({ rowHeight: PAGE_ROW_HEIGHT, chrome: 280, min: 5, max: 20, mobileScale: 1.5 })

  const load = async () => {
    setLoading(true)
    try {
      const r = await api.images()
      setImages(r.images || [])
      setLoadError(false)
    } catch {
      setLoadError(true)
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => { load() }, [])

  useEffect(() => {
    const onScanDone = () => load()
    window.addEventListener(SCAN_DONE_EVENT, onScanDone)
    return () => window.removeEventListener(SCAN_DONE_EVENT, onScanDone)
  }, [])

  useEffect(() => { setPage(1) }, [filter, query])

  const filtered = useMemo(() => {
    let out = images
    if (filter === 'ignored') out = out.filter((i) => i.ignored)
    else if (filter) out = out.filter((i) => !i.ignored && i.status === filter)
    if (query) out = out.filter((i) => i.reference.toLowerCase().includes(query.toLowerCase()))
    return [...out].sort(
      (a, b) => (STATUS_ORDER[a.status] ?? 9) - (STATUS_ORDER[b.status] ?? 9) || a.reference.localeCompare(b.reference),
    )
  }, [images, query, filter])

  const total = filtered.length
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const currentPage = Math.min(page, totalPages)
  const pageItems = useMemo(() => {
    const start = (currentPage - 1) * pageSize
    return filtered.slice(start, start + pageSize)
  }, [filtered, currentPage, pageSize])

  // 窗口变矮导致每页条数减少时，把页码收进合法范围。
  useEffect(() => {
    if (page > totalPages) setPage(totalPages)
  }, [page, totalPages])

  const goPage = (p) => {
    setPage(p)
    listRef.current?.scrollTo({ top: 0, behavior: 'smooth' })
  }

  const onAdd = async (e) => {
    e.preventDefault()
    if (!newRef.trim()) return
    setAdding(true)
    try {
      await api.addImage(newRef.trim())
      setNewRef('')
      await load()
      toast('success', `已添加镜像：${newRef.trim()}`)
    } catch (e) {
      toast('error', e?.message || '添加失败，请确认引用格式（如 nginx:latest）')
    } finally {
      setAdding(false)
    }
  }

  const onRemove = async (id) => {
    try {
      await api.removeImage(id)
      setConfirmId(null)
      await load()
      toast('success', '已移除该镜像')
    } catch (e) {
      setConfirmId(null)
      toast('error', e?.message || '移除失败，请检查该镜像是否仍被容器使用')
    }
  }

  const onToggleIgnore = async (img) => {
    try {
      await api.setIgnored(img.id, !img.ignored)
      await load()
      toast('success', img.ignored ? '已恢复该镜像的更新检测' : '已忽略该镜像（跳过全部检测）')
    } catch (e) {
      toast('error', e?.message || '操作失败，请重试')
    }
  }

  const onSetMode = async (img, mode) => {
    if (mode === (img.mode || 'auto')) return
    try {
      await api.setMode(img.id, mode)
      await load()
      toast('success', '检测模式已更新，下次扫描生效')
    } catch (e) {
      toast('error', e?.message || '检测模式更新失败，请稍后重试')
    }
  }

  const pickOverview = (key) => setFilter((f) => (f === key ? '' : key))
  const confirmImg = images.find((i) => i.id === confirmId)

  return (
    <div className="flex flex-col gap-3">
      <PageHeader
        title="镜像"
        description="状态筛选、检测模式与忽略设置；有更新的排在前。"
        actions={
          <form onSubmit={onAdd} className="flex items-center gap-1.5">
            <input
              value={newRef}
              onChange={(e) => setNewRef(e.target.value)}
              placeholder="添加引用，如 redis:7"
              aria-label="添加镜像引用"
              className="w-32 rounded-lg border border-zinc-200 bg-zinc-50 px-2 py-1.5 text-xs outline-none focus:border-blue-500 sm:w-48 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100"
            />
            <button disabled={adding} className="h-11 rounded-lg bg-zinc-900 px-2.5 text-xs font-medium text-white disabled:opacity-60 dark:bg-white dark:text-zinc-900 sm:h-8">
              {adding ? '…' : '添加'}
            </button>
          </form>
        }
      />

      <div className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border border-zinc-200 bg-white px-3 py-2 dark:border-zinc-800 dark:bg-zinc-900">
        <span className="text-[11px] text-zinc-500 dark:text-zinc-400">状态筛选</span>
        {OVERVIEW.map((s) => {
          const v = s.count ? s.count(images) : images.filter((i) => i.status === s.key).length
          if (v === 0 && filter !== s.key) return null
          const active = filter === s.key
          return (
            <button
              key={s.key}
              onClick={() => pickOverview(s.key)}
              aria-pressed={active}
              className={`flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-xs transition-colors ${active ? 'bg-zinc-100 font-medium dark:bg-zinc-800' : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'}`}
            >
              <span className={`h-1.5 w-1.5 rounded-full ${s.dot}`} />
              {s.label}
              <span className="font-semibold tabular-nums text-zinc-800 dark:text-zinc-100">{v}</span>
            </button>
          )
        })}
        <input
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="搜索引用…"
          aria-label="搜索镜像引用"
          className="ml-auto w-28 rounded-lg border border-zinc-200 bg-zinc-50 px-2 py-1 text-xs outline-none focus:border-blue-500 sm:w-40 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100"
        />
        {filter && (
          <button onClick={() => setFilter('')} className="text-[11px] text-blue-600 hover:underline dark:text-blue-400">清除筛选</button>
        )}
      </div>

      <div ref={listRef} className="min-w-0">
        {loading && images.length === 0 ? (
          <Spinner label="加载镜像…" />
        ) : loadError ? (
          <ErrorState message="镜像列表加载失败" onRetry={load} />
        ) : images.length === 0 ? (
          <div className="rounded-xl border border-zinc-200 px-3 py-8 text-center text-sm text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
            尚未添加镜像。用右上角输入框添加引用，如 nginx:latest。
          </div>
        ) : filtered.length === 0 ? (
          <div className="rounded-xl border border-zinc-200 px-3 py-8 text-center text-sm text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
            没有匹配的镜像。调整筛选或搜索词后再试。
          </div>
        ) : (
          <>
            <div className="overflow-hidden rounded-xl border border-zinc-200 dark:border-zinc-800">
              {pageItems.map((img) => (
                <div key={img.id} className={`${DENSE_ROW} flex-wrap gap-y-2 py-2.5`}>
                  {/* 窄屏第一行独占整行：镜像名 + 状态，避免被右侧操作挤到不可见 */}
                  <div className="flex w-full min-w-0 items-center gap-2.5 sm:w-auto sm:flex-1">
                    <StatusBadge status={img.status} />
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <span className="truncate text-sm font-medium text-zinc-800 dark:text-zinc-100" title={img.reference}>{img.reference}</span>
                        {img.ignored && <span className="shrink-0 rounded bg-zinc-100 px-1 text-[10px] text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">忽略</span>}
                      </div>
                      <div className="mt-0.5 flex items-center gap-1.5 text-[11px] text-zinc-500 dark:text-zinc-400">
                        <span>{img.source === 'docker' ? 'Docker' : img.source === 'default' ? '演示' : '手动'}</span>
                        <span>·</span>
                        <span>{img.last_check ? `扫描于 ${fmtShort(img.last_check)}` : '未扫描'}</span>
                      </div>
                      {/* 窄屏直接显示摘要；宽屏由右侧独立列承载，避免信息只藏在 title 里 */}
                      <div className="mt-0.5 truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400 lg:hidden">
                        本 {shortDigest(img.local_digest)} → 远 {shortDigest(img.remote_digest)}
                      </div>
                    </div>
                  </div>

                  <div className="hidden w-48 shrink-0 flex-col gap-0.5 font-mono text-[11px] text-zinc-500 dark:text-zinc-400 lg:flex">
                    <span title={img.local_digest}>本 {shortDigest(img.local_digest)}</span>
                    <span title={img.remote_digest}>远 {shortDigest(img.remote_digest)}</span>
                  </div>

                  <div className="ml-auto flex shrink-0 items-center gap-1.5">
                    <select
                      value={img.mode || 'auto'}
                      disabled={img.ignored}
                      onChange={(e) => onSetMode(img, e.target.value)}
                      title={img.ignored ? '已忽略的镜像不执行检测' : `当前生效：${modeLabel(img.effective_mode)}`}
                      aria-label={`${img.reference} 检测模式`}
                      className="w-24 shrink-0 rounded-lg border border-zinc-200 bg-zinc-50 px-1.5 py-1 text-[11px] text-zinc-600 outline-none disabled:opacity-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-300 sm:w-28"
                    >
                      <option value="auto">自动</option>
                      <option value="digest-only">仅摘要</option>
                      <option value="pin-watch">锁定+标签</option>
                    </select>

                    <button onClick={() => navigate('/compare?id=' + img.id)} className={ICON_BTN}>详情</button>
                    <button
                      onClick={() => onToggleIgnore(img)}
                      title={img.ignored ? '恢复检测' : '忽略后跳过全部检测'}
                      className={img.ignored ? BTN_SUCCESS_TEXT : ICON_BTN}
                    >
                      {img.ignored ? '恢复' : '忽略'}
                    </button>
                    <button onClick={() => setConfirmId(img.id)} title="移除该镜像" className={`${ICON_BTN} hover:border-rose-200 hover:text-rose-500 dark:hover:border-rose-800`}>移除</button>
                  </div>
                </div>
              ))}
            </div>
            <div className="mt-2">
              <Pagination page={currentPage} total={total} pageSize={pageSize} onChange={goPage} />
            </div>
          </>
        )}
      </div>

      <ConfirmDialog
        open={confirmId !== null}
        title="移除镜像"
        description={confirmImg ? `确定要移除「${confirmImg.reference}」吗？此操作不可撤销，本地与远端摘要记录将被删除。` : '确定要移除该镜像吗？'}
        confirmText="确认移除"
        danger
        onConfirm={() => confirmId !== null && onRemove(confirmId)}
        onCancel={() => setConfirmId(null)}
      />
    </div>
  )
}
