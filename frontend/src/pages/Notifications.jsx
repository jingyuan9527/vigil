import { useEffect, useRef, useState } from 'react'
import { useOutletContext } from 'react-router-dom'
import { api, fmtShort, shortDigest, SCAN_DONE_EVENT } from '../api/client'
import BentoCard from '../components/BentoCard'
import PageHeader from '../components/PageHeader'
import Spinner from '../components/Spinner'
import Pagination from '../components/Pagination'
import ConfirmDialog from '../components/ConfirmDialog'
import ErrorState from '../components/ErrorState'
import { useToast } from '../components/Toast'
import usePageSize from '../hooks/usePageSize'
import Icon from '../components/Icon'
import { BTN_DANGER_TEXT, BTN_SOLID, ICON_BTN } from '../components/ui'

// 单行含标题与标签两行，实测桌面端 57px；估小会让列表把页面撑出滚动条。
const PAGE_ROW_HEIGHT = 57

// 分组定义：高优先级在前，互不混排（需求：按优先级分级呈现）。
const GROUPS = [
  {
    key: 'update',
    title: '有更新',
    desc: '同一标签的远端摘要已变化，建议尽快拉取更新',
    match: (n) => n.type !== 'new-tag',
    icon: (
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <path d="M12 2v8" /><path d="m8 6 4-4 4 4" /><circle cx="12" cy="15" r="6" /><path d="M12 12v6" />
      </svg>
    ),
    iconCls: 'bg-amber-100 text-amber-600 dark:bg-amber-500/15 dark:text-amber-300',
    countCls: 'bg-amber-100 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300',
    rowAccent: 'bg-amber-500',
  },
  {
    key: 'new-tag',
    title: '可选更新',
    desc: '仓库中出现更高的独立版本标签，可按需升级',
    match: (n) => n.type === 'new-tag',
    icon: <Icon name="alert" size={16} />,
    iconCls: 'bg-blue-100 text-blue-600 dark:bg-blue-500/15 dark:text-blue-300',
    countCls: 'bg-blue-100 text-blue-700 dark:bg-blue-500/15 dark:text-blue-300',
    rowAccent: 'bg-blue-500',
  },
]

export default function Notifications() {
  const toast = useToast()
  const { refreshNotifs, dashboardRefresh } = useOutletContext() || {}
  const [items, setItems] = useState([])
  const [loading, setLoading] = useState(true)
  const [unreadOnly, setUnreadOnly] = useState(false)
  const [scanning, setScanning] = useState(false)
  const [pages, setPages] = useState({ update: 1, 'new-tag': 1 }) // 各组独立分页
  const [collapsed, setCollapsed] = useState({ update: false, 'new-tag': false }) // 各组独立折叠
  const [cursor, setCursor] = useState(0) // 当前已加载的最小 ID，用于加载更多
  const [loadingMore, setLoadingMore] = useState(false)
  const [hasMore, setHasMore] = useState(true) // 后端是否还有更早的通知（每页满 100 条才可能有）
  const [confirmClear, setConfirmClear] = useState(false) // 清空已读确认弹窗
  const [confirmRescan, setConfirmRescan] = useState(false) // 强制扫描确认弹窗
  const [loadError, setLoadError] = useState(false)
  // 每组单页条数随视口高度自适应：两列合计一屏可见，翻页不用滚动。
  const pageSize = usePageSize({ rowHeight: PAGE_ROW_HEIGHT, chrome: 330, min: 4, max: 10, mobileScale: 1.6 })
  const pollRef = useRef(null) // 强制扫描轮询器：登记到 ref 供卸载清理
  const listRef = useRef(null)

  // 卸载时清掉仍在跑的扫描轮询，防止悬空定时器继续 setState
  useEffect(() => () => clearInterval(pollRef.current), [])

  const load = async (nextCursor, silent) => {
    if (!silent) setLoading(true)
    try {
      const r = await api.notifications(unreadOnly, nextCursor || 0)
      const notified = r.notifications || []
      // 后端分页上限 100：返回不足 100 条说明已到底，隐藏「加载更多」
      setHasMore(notified.length >= 100)
      if (nextCursor) {
        setItems((prev) => [...prev, ...notified])
        setCursor(notified.length > 0 ? notified[notified.length - 1].id : nextCursor)
      } else {
        setItems(notified)
        setCursor(notified.length > 0 ? notified[notified.length - 1].id : 0)
      }
      setLoadError(false)
    } catch {
      setLoadError(true)
    } finally {
      setLoading(false)
    }
  }

  // 加载更多更早的通知（按最小 ID 继续翻页；silent 避免整屏闪 Spinner）
  const loadMore = async () => {
    if (loadingMore || !hasMore || cursor === 0) return
    setLoadingMore(true)
    try {
      await load(cursor, true)
    } finally {
      setLoadingMore(false)
    }
  }

  useEffect(() => {
    load()
    // eslint-disable-next-line
  }, [unreadOnly])

  // 切换筛选后两组都回到第 1 页并重置 cursor
  useEffect(() => {
    setPages({ update: 1, 'new-tag': 1 })
    setCursor(0)
  }, [unreadOnly])

  const markRead = async (id) => {
    try {
      await api.markRead(id)
      // 本地更新已读状态，不重新拉取：保留已加载的更早分页，也避免整屏闪 Spinner。
      // unreadOnly 筛选下直接移除该条（筛选条件即未读）。
      setItems((prev) =>
        prev
          .filter((n) => !(unreadOnly && n.id === id))
          .map((n) => (n.id === id ? { ...n, read: true } : n)),
      )
      refreshNotifs?.()
      dashboardRefresh?.()
    } catch (e) {
      toast('error', e?.message || '标记已读失败，请刷新后重试')
    }
  }

  const markAll = async () => {
    try {
      await api.markAllRead()
      if (unreadOnly) {
        setItems([])
      } else {
        setItems((prev) => prev.map((n) => ({ ...n, read: true })))
      }
      refreshNotifs?.()
      dashboardRefresh?.()
      toast('success', '已将全部通知标记为已读')
    } catch (e) {
      toast('error', e?.message || '全部标记已读失败，请刷新后重试')
    }
  }

  // 清空已读：手动归档历史（未读不受影响；去重基线独立，不影响防刷屏）
  const onClearRead = async () => {
    try {
      await api.clearReadNotifs()
      setItems((prev) => prev.filter((n) => !n.read))
      setConfirmClear(false)
      toast('success', '已清空已读通知')
    } catch (e) {
      setConfirmClear(false)
      toast('error', e?.message || '清空已读失败，请稍后重试')
    }
  }

  // 一键对所有镜像重新检测更新（强制扫描：对所有版本差异补发通知）
  const rescanAll = async () => {
    if (scanning) return
    setScanning(true)
    try {
      await api.scanNow(true)
      toast('success', '已触发强制重新扫描，版本差异将逐一补报，结果稍后自动刷新')
      refreshNotifs?.() // 立刻让顶栏进入 running 态
    } catch (e) {
      toast('error', e?.message || '触发扫描失败，请确认当前没有扫描正在进行')
      setScanning(false)
      return
    }
    // 与顶栏「立即扫描」一致：容器更新 + 扫描的完整周期可能远超 3 分钟，
    // 且 cycle_running 覆盖整个周期，不能只看单次 scan 的 running。
    const deadline = Date.now() + 30 * 60_000
    clearInterval(pollRef.current) // 组件生命周期内重复触发时先清旧轮询
    pollRef.current = setInterval(async () => {
      if (Date.now() > deadline) {
        clearInterval(pollRef.current)
        setScanning(false)
        refreshNotifs?.()
        window.dispatchEvent(new Event(SCAN_DONE_EVENT))
        return
      }
      try {
        const s = await api.scans()
        const cur = s.scans && s.scans[0]
        const running = s.cycle_running !== undefined ? s.cycle_running : !!cur && cur.status === 'running'
        if (running) return
        clearInterval(pollRef.current)
        setScanning(false)
        await load()
        refreshNotifs?.()
        // 广播扫描完成：镜像页 / 详情页据此自动刷新数据
        window.dispatchEvent(new Event(SCAN_DONE_EVENT))
      } catch {
        /* 单次轮询失败忽略，下一轮重试 */
      }
    }, 3000)
  }

  const unread = items.filter((i) => !i.read).length
  const readCount = items.filter((i) => i.read).length // 当前已加载窗口内的已读数（用于禁用清空按钮）
  const grouped = GROUPS.map((g) => ({ ...g, list: items.filter(g.match) }))
  const hasAny = items.length > 0

  const goPage = (key) => (p) => {
    setPages((prev) => ({ ...prev, [key]: p }))
    listRef.current?.scrollTo({ top: 0, behavior: 'smooth' })
  }

  return (
    <div className="flex flex-col gap-3">
      <PageHeader
        title="通知"
        description="按优先级分组的镜像更新提醒。"
        actions={
          <>
            <button
              onClick={() => setUnreadOnly((v) => !v)}
              className={unreadOnly ? BTN_SOLID : ICON_BTN}
            >
              {unreadOnly ? '仅看未读' : '显示全部'}
            </button>
            <button onClick={markAll} disabled={unread === 0} className={ICON_BTN}>全部已读</button>
            <button onClick={() => setConfirmClear(true)} disabled={readCount === 0} className={BTN_DANGER_TEXT}>清空已读</button>
            <button onClick={() => setConfirmRescan(true)} disabled={scanning} className={BTN_SOLID}>
              {scanning ? '扫描中…' : '重新扫描'}
            </button>
          </>
        }
      />

      {/* 概览：单行紧凑统计条（密度优先） */}
      <BentoCard className="shrink-0 flex flex-wrap items-center gap-x-5 gap-y-2">
        {[
          { label: '有更新', v: grouped[0].list.length, dot: 'bg-amber-500', num: 'text-amber-600 dark:text-amber-400' },
          { label: '可选更新', v: grouped[1].list.length, dot: 'bg-blue-500', num: 'text-blue-600 dark:text-blue-400' },
          { label: '未读', v: unread, dot: 'bg-zinc-400 dark:bg-zinc-500', num: 'text-zinc-900 dark:text-zinc-100' },
        ].map((s) => (
          <div key={s.label} className="flex items-center gap-2.5">
            <span className={`h-2.5 w-2.5 shrink-0 rounded-full ${s.dot}`} />
            <span className="text-sm text-zinc-500 dark:text-zinc-400">{s.label}</span>
            <span className={`text-base font-semibold tabular-nums ${s.num}`}>{s.v}</span>
          </div>
        ))}
        <span className="ml-auto text-xs text-zinc-500 dark:text-zinc-400">共 {items.length} 条 · 点击组头可折叠</span>
      </BentoCard>

      {/* 分组列表：宽屏左右两列（高优先级在左），各组独立折叠 + 分页。
          卡片按内容高度排布，不强制等高，避免短组被长组拉出一屏空白。 */}
      <div ref={listRef} className="min-w-0">
      {loading ? (
        <Spinner label="加载通知…" />
      ) : loadError ? (
        <ErrorState message="通知加载失败" onRetry={() => load()} />
      ) : !hasAny ? (
        <div className="rounded-xl border border-zinc-200 px-3 py-6 text-center text-sm text-zinc-500 dark:border-zinc-800 dark:text-zinc-400">
          {unreadOnly ? '没有未读通知' : '暂无通知 — 镜像远端摘要变化时会在这里生成提醒'}
        </div>
      ) : (
        <div className="grid items-start gap-3 lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
          {grouped.map((g) => (
            <NotifGroup
              key={g.key}
              group={g}
              page={pages[g.key]}
              pageSize={pageSize}
              collapsed={collapsed[g.key]}
              onToggle={() => setCollapsed((prev) => ({ ...prev, [g.key]: !prev[g.key] }))}
              onPage={goPage(g.key)}
              onMarkRead={markRead}
            />
          ))}
        </div>
      )}

      {/* 加载更多：当还有更早通知且加载状态允许时显示 */}
      {!loading && !loadingMore && hasMore && cursor > 0 && items.length > 0 && (
        <div className="flex justify-center shrink-0">
          <button
            onClick={loadMore}
            className="rounded-xl border border-zinc-200 px-5 py-2 text-sm font-medium text-zinc-600 transition-colors hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
          >
            加载更多通知
          </button>
        </div>
      )}
      {loadingMore && (
        <div className="flex justify-center shrink-0">
          <span className="text-xs text-zinc-500 dark:text-zinc-400 animate-pulse">加载中…</span>
        </div>
      )}
      </div>

      <ConfirmDialog
        open={confirmRescan}
        title="全部重新扫描"
        description="强制扫描会无视去重与已读，把所有存在版本差异的镜像重新广播通知（含钉钉，每次触发都会再次推送）。适合复盘或找回提醒；只是想检查最新状态请用顶栏「立即扫描」。"
        confirmText="开始强制扫描"
        onConfirm={() => {
          setConfirmRescan(false)
          rescanAll()
        }}
        onCancel={() => setConfirmRescan(false)}
      />

      <ConfirmDialog
        open={confirmClear}
        title="清空已读通知"
        description="将删除所有已读通知，未读通知不受影响；去重不受影响，常规扫描不会因此重复提醒。此操作不可撤销。"
        confirmText="确认清空"
        danger
        onConfirm={onClearRead}
        onCancel={() => setConfirmClear(false)}
      />
    </div>
  )
}

/* 单个分组：容器 + divide-y 行式列表（不嵌套卡片，规范规则 G） */
function NotifGroup({ group, page, pageSize, collapsed, onToggle, onPage, onMarkRead }) {
  const total = group.list.length
  const totalPages = Math.max(1, Math.ceil(total / pageSize))
  const cur = Math.min(page, totalPages)
  const pageItems = group.list.slice((cur - 1) * pageSize, cur * pageSize)

  return (
    /* 卡片按自身内容高度收缩（不拉伸成等高空白卡） */
    <section className="flex min-w-0 flex-col overflow-hidden rounded-xl border border-zinc-200 bg-white dark:border-zinc-800 dark:bg-zinc-900">
      {/* 组头：图标 + 标题 + 计数 + 折叠 */}
      <button
        onClick={onToggle}
        aria-expanded={!collapsed}
        className="flex w-full shrink-0 items-center gap-2 px-3 py-2 text-left transition-colors hover:bg-zinc-50 dark:hover:bg-zinc-800/50"
      >
        <span className={`flex h-6 w-6 shrink-0 items-center justify-center rounded-lg ${group.iconCls}`}>{group.icon}</span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2.5">
            <span className="text-sm font-semibold text-zinc-900 dark:text-zinc-100">{group.title}</span>
            <span className={`rounded-md px-1.5 py-0.5 text-[11px] font-semibold tabular-nums ${group.countCls}`}>{total}</span>
          </div>
          <p className="mt-0.5 truncate text-xs text-zinc-500 dark:text-zinc-400">{group.desc}</p>
        </div>
        <svg
          width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"
          className={`shrink-0 text-zinc-500 dark:text-zinc-400 transition-transform duration-200 ${collapsed ? '' : 'rotate-180'}`}
        >
          <path d="m6 9 6 6 6-6" />
        </svg>
      </button>

      {!collapsed && (
        total === 0 ? (
          <div className="flex items-center justify-center border-t border-zinc-100 px-4 py-5 text-center text-sm text-zinc-500 md:px-5 dark:border-zinc-800 dark:text-zinc-400">
            本组暂无通知
          </div>
        ) : (
          <>
            <ul className="divide-y divide-zinc-100 dark:divide-zinc-800">
              {pageItems.map((n) => (
                <li key={n.id} className="flex items-start gap-2 px-3 py-2 transition-colors hover:bg-zinc-50 dark:hover:bg-zinc-800/50">
                  <span className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${n.read ? 'bg-zinc-300 dark:bg-zinc-600' : group.rowAccent}`} />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate text-sm font-semibold text-zinc-900 dark:text-zinc-100" title={n.reference}>{n.reference}</span>
                      <span className="flex shrink-0 items-center gap-2">
                        {n.read && (
                          <span className="rounded-md bg-zinc-100 px-1.5 py-0.5 text-[10px] font-medium text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">已读</span>
                        )}
                        <span className="text-[11px] tabular-nums text-zinc-500 dark:text-zinc-400">{fmtShort(n.created_at)}</span>
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 font-mono text-xs text-zinc-500 dark:text-zinc-400">
                      {n.type === 'new-tag' ? (
                        <>
                          <span>{n.old_tag || '—'}</span>
                          <span className="text-zinc-300 dark:text-zinc-600">→</span>
                          <span className="font-medium text-blue-600 dark:text-blue-300">{n.new_tag}</span>
                        </>
                      ) : n.latest_tag ? (
                        <>
                          <span>最新版本</span>
                          <span className="font-medium text-amber-600 dark:text-amber-300" title={n.latest_tag}>{n.latest_tag}</span>
                        </>
                      ) : (
                        /* 无版本 tag 的仓库拿不到版本号，摘要是其唯一的具体变更证据 */
                        <>
                          <span title={n.old_digest}>{shortDigest(n.old_digest)}</span>
                          <span className="text-zinc-300 dark:text-zinc-600">→</span>
                          <span title={n.new_digest}>{shortDigest(n.new_digest)}</span>
                        </>
                      )}
                    </div>
                  </div>
                  {!n.read && (
                    <button
                      onClick={() => onMarkRead(n.id)}
                      title="标记为已读"
                      className="shrink-0 rounded-lg border border-zinc-200 px-2 py-0.5 text-[11px] text-zinc-600 transition-colors hover:bg-zinc-100 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
                    >
                      标为已读
                    </button>
                  )}
                </li>
              ))}
            </ul>
            {/* 底部页脚：仅多页时出现分页条，单页只留一行计数 */}
            <div className="border-t border-zinc-100 px-3 py-2 dark:border-zinc-800">
              {total > pageSize ? (
                <Pagination page={cur} total={total} pageSize={pageSize} onChange={onPage} />
              ) : (
                <p className="flex h-9 items-center text-xs text-zinc-500 dark:text-zinc-400">共 {total} 条</p>
              )}
            </div>
          </>
        )
      )}
    </section>
  )
}
