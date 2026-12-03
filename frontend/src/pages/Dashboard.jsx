import { useEffect, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, fmtTime, fmtShort, scanStatusLabel, shortDigest } from '../api/client'
import { useAuth } from '../context/AuthContext'
import PageHeader from '../components/PageHeader'
import StatusBadge from '../components/StatusBadge'
import Spinner from '../components/Spinner'
import ErrorState from '../components/ErrorState'
import { DENSE_ROW } from '../components/ui'

const POLL_INTERVAL_MS = 30_000
const UPDATE_LABELS = {
  success: '成功',
  failed: '失败',
  'rolled-back': '已回滚',
  running: '更新中',
  skipped: '已跳过',
}

function updateTone(status) {
  if (status === 'success') return 'text-emerald-600 dark:text-emerald-400'
  if (status === 'failed' || status === 'rolled-back') return 'text-rose-600 dark:text-rose-400'
  if (status === 'running') return 'text-blue-600 dark:text-blue-400'
  return 'text-zinc-500 dark:text-zinc-400'
}

export default function Dashboard() {
  const navigate = useNavigate()
  const { registerDashboardRefresh } = useAuth()
  const [stats, setStats] = useState(null)
  const [images, setImages] = useState([])
  const [notifs, setNotifs] = useState([])
  const [monitor, setMonitor] = useState(null)
  const [updateLog, setUpdateLog] = useState([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState(false)
  const loadedRef = useRef(false)

  const loadAll = async () => {
    try {
      const [s, imgs, n, m, u] = await Promise.all([
        api.stats(), api.images(), api.notifications(false), api.monitor(), api.containerUpdates(8),
      ])
      setStats(s)
      setImages(imgs.images || [])
      setNotifs((n.notifications || []).slice(0, 5))
      setMonitor(m)
      setUpdateLog(u.updates || [])
      setError(false)
    } catch {
      setError(true)
    } finally {
      setLoading(false)
    }
  }

  const retry = () => {
    setError(false)
    setLoading(true)
    loadAll()
  }

  useEffect(() => {
    loadedRef.current = true
    loadAll()
    registerDashboardRefresh(() => {
      if (loadedRef.current) loadAll()
    })
    const id = setInterval(loadAll, POLL_INTERVAL_MS)
    return () => {
      loadedRef.current = false
      registerDashboardRefresh(null)
      clearInterval(id)
    }
  }, [])

  if (loading) return <Spinner label="加载仪表盘…" />
  if (!stats) return error ? <ErrorState message="仪表盘数据加载失败" onRetry={retry} /> : <Spinner label="加载仪表盘…" />

  const updates = images.filter((i) => i.status === 'update-available')
  const recent = updateLog.slice(0, 6)
  const targets = (monitor?.containers || [])
    .filter((c) => c.target || c.last_update)
    .slice(0, 6)
  const metrics = [
    { label: '容器更新', value: recent.length, hint: monitor?.updating ? '进行中' : `${targets.length} 个目标` },
    { label: '有更新镜像', value: stats.update_available, hint: `共 ${stats.total} 个` },
    { label: '未读通知', value: stats.unread_notifications, hint: `已存 ${notifs.length} 条` },
    { label: '最近扫描', value: stats.last_scan_at ? fmtShort(stats.last_scan_at) : '—', hint: scanStatusLabel(stats.last_scan_status) },
  ]

  return (
    <div className="flex flex-col gap-3">
      <PageHeader
        title="仪表盘"
        description="容器更新状态优先，其次镜像更新与扫描概况。"
        actions={
          <button onClick={() => navigate('/containers')} className="rounded-lg border border-zinc-200 px-2.5 py-1.5 text-xs font-medium text-zinc-600 hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800">
            管理容器 →
          </button>
        }
      />

      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto pr-0.5">
        <div className="grid grid-cols-2 gap-px overflow-hidden rounded-xl border border-zinc-200 bg-zinc-200 lg:grid-cols-4 dark:border-zinc-800 dark:bg-zinc-800">
          {metrics.map((m) => (
            <div key={m.label} className="bg-white px-3 py-2 dark:bg-zinc-900">
              <div className="text-[11px] text-zinc-500 dark:text-zinc-400">{m.label}</div>
              <div className="mt-0.5 flex items-baseline gap-2">
                <span className="text-lg font-semibold tabular-nums text-zinc-900 dark:text-zinc-100">{m.value}</span>
                <span className="truncate text-[11px] text-zinc-500 dark:text-zinc-400">{m.hint}</span>
              </div>
            </div>
          ))}
        </div>

        <div className="grid gap-3 xl:grid-cols-12">
          <Panel
            title="容器更新"
            className="xl:col-span-7"
            extra={
              <span className="flex items-center gap-2 text-[11px] text-zinc-500 dark:text-zinc-400">
                {monitor?.updating && <span className="rounded bg-blue-50 px-1.5 py-0.5 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300">更新中</span>}
                <button onClick={() => navigate('/containers')} className="hover:text-zinc-700 hover:underline dark:hover:text-zinc-200">全部记录 →</button>
              </span>
            }
          >
            {recent.length > 0 ? (
              recent.map((u) => (
                <div key={u.id} className={DENSE_ROW}>
                  <span className={`w-14 shrink-0 text-[11px] font-medium ${updateTone(u.status)}`}>{UPDATE_LABELS[u.status] || u.status}</span>
                  <span className="min-w-0 flex-1 truncate text-sm font-medium text-zinc-800 dark:text-zinc-100" title={u.container_name}>{u.container_name}</span>
                  <span className="hidden min-w-0 flex-1 truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400 sm:block" title={u.image_ref}>{u.image_ref || '—'}</span>
                  <span className="shrink-0 text-[11px] tabular-nums text-zinc-500 dark:text-zinc-400">{fmtShort(u.started_at)}</span>
                </div>
              ))
            ) : targets.length > 0 ? (
              targets.map((c) => (
                <div key={c.name} className={DENSE_ROW}>
                  <span className="w-14 shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">待更新</span>
                  <span className="min-w-0 flex-1 truncate text-sm font-medium text-zinc-800 dark:text-zinc-100">{c.name}</span>
                  <span className="hidden flex-1 truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400 sm:block">{c.image || '—'}</span>
                  <span className="shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">{c.mode === 'auto' ? '自动' : '通知'}</span>
                </div>
              ))
            ) : (
              <div className="px-3 py-6 text-center text-sm text-zinc-500 dark:text-zinc-400">
                尚无容器更新记录；在「容器」页勾选目标或手动立即更新。
              </div>
            )}
          </Panel>

          <div className="flex min-w-0 flex-col gap-3 xl:col-span-5">
            <Panel
              title="镜像更新"
              extra={<button onClick={() => navigate('/images')} className="text-[11px] text-zinc-500 dark:text-zinc-400 hover:text-zinc-700 hover:underline dark:hover:text-zinc-200">查看全部 →</button>}
            >
              {updates.length === 0 ? (
                <div className="px-3 py-6 text-center text-sm text-zinc-500 dark:text-zinc-400">暂无镜像更新</div>
              ) : (
                updates.slice(0, 6).map((i) => (
                  <div key={i.id} className={DENSE_ROW}>
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-sm font-medium text-zinc-800 dark:text-zinc-100">{i.reference}</div>
                      <div className="truncate font-mono text-[11px] text-zinc-500 dark:text-zinc-400">
                        {shortDigest(i.local_digest)} → {shortDigest(i.remote_digest)}
                      </div>
                    </div>
                    <StatusBadge status={i.status} />
                  </div>
                ))
              )}
            </Panel>

            <Panel
              title="扫描与提醒"
              extra={<span className="text-[11px] text-zinc-500 dark:text-zinc-400">最近 {notifs.length} 条</span>}
            >
              <div className={DENSE_ROW}>
                <span className="w-20 shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">最近扫描</span>
                <span className="text-sm text-zinc-700 dark:text-zinc-200">{stats.last_scan_at ? fmtTime(stats.last_scan_at) : '暂无'}</span>
                <span className="ml-auto text-[11px] text-zinc-500 dark:text-zinc-400">{scanStatusLabel(stats.last_scan_status)}</span>
              </div>
              <div className={DENSE_ROW}>
                <span className="w-20 shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">状态分布</span>
                <span className="text-sm text-zinc-700 dark:text-zinc-200">
                  最新 {stats.up_to_date} · 更新 {stats.update_available} · 未知 {stats.unknown}
                </span>
              </div>
              {notifs.length === 0 ? (
                <div className="px-3 py-4 text-center text-sm text-zinc-500 dark:text-zinc-400">暂无提醒</div>
              ) : (
                notifs.slice(0, 3).map((n) => (
                  <div key={n.id} className={DENSE_ROW}>
                    <span className="min-w-0 flex-1 truncate text-sm text-zinc-700 dark:text-zinc-200">{n.reference}</span>
                    <span className="shrink-0 text-[11px] text-zinc-500 dark:text-zinc-400">{fmtShort(n.created_at)}</span>
                  </div>
                ))
              )}
            </Panel>
          </div>
        </div>
      </div>
    </div>
  )
}

function Panel({ title, extra, children, className = '' }) {
  return (
    <section className={`overflow-hidden rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900 ${className}`}>
      <header className="flex items-center justify-between gap-2 border-b border-zinc-100 px-3 py-2 dark:border-zinc-800">
        <h2 className="text-xs font-semibold text-zinc-700 dark:text-zinc-200">{title}</h2>
        {extra}
      </header>
      {children}
    </section>
  )
}
