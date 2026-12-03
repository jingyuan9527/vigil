import { useEffect, useState } from 'react'
import { NavLink, Outlet, useNavigate } from 'react-router-dom'
import { api, fmtTime, scanStatusLabel, SCAN_DONE_EVENT } from '../api/client'
import { useTheme } from '../context/ThemeContext'
import { useAuth } from '../context/AuthContext'
import { useToast } from './Toast'
import Logo from './Logo'
import Drawer from './Drawer'

const nav = [
  { to: '/', label: '仪表盘', icon: GridIcon, end: true },
  { to: '/images', label: '镜像', icon: ImagesIcon },
  { to: '/containers', label: '容器', icon: ContainerIcon },
  { to: '/notifications', label: '通知', icon: BellIcon },
  { to: '/settings', label: '设置', icon: GearIcon },
]

export default function Layout() {
  const { theme, toggle } = useTheme()
  const { logout } = useAuth()
  const toast = useToast()
  const navigate = useNavigate()
  const [unread, setUnread] = useState(0)
  const [scanning, setScanning] = useState(false)
  const [lastScan, setLastScan] = useState(null)
  const [version, setVersion] = useState('')
  const [helpOpen, setHelpOpen] = useState(false)

  const refresh = async () => {
    // 版本号独立于通知/扫描：health 不可用时只隐藏版本，不影响顶栏其余数据。
    try {
      const h = await api.health()
      setVersion(h.version || '')
    } catch {
      /* ignore */
    }
    try {
      const n = await api.notifications(true)
      setUnread(n.count || 0)
      const s = await api.scans()
      if (s.scans && s.scans.length) setLastScan(s.scans[0])
    } catch {
      /* ignore */
    }
  }

  useEffect(() => {
    refresh()
  }, [])

  const onScan = async () => {
    setScanning(true)
    try {
      await api.scanNow()
      refresh() // 立刻把顶栏置为 running
    } catch (e) {
      // 容器更新持锁时后端返回 409：直接告知原因，不再假装扫描已开始。
      console.error('start scan failed', e)
      toast('error', e.message || '扫描启动失败')
      setScanning(false)
      return
    }
    // 轮询扫描状态直到结束：扫描耗时随镜像数变化，固定延时刷新会停在过期的 running 状态
    // 容器自动更新可能拉取大镜像并等待健康检查，固定 3 分钟会提前结束轮询。
    const deadline = Date.now() + 30 * 60_000
    const timer = setInterval(async () => {
      if (Date.now() > deadline) {
        clearInterval(timer)
        setScanning(false)
        window.dispatchEvent(new Event(SCAN_DONE_EVENT))
        return
      }
      try {
        const s = await api.scans()
        const cur = s.scans && s.scans[0]
        // cycle_running 覆盖「先更新、后扫描」的整个周期；旧后端无该字段时回退到 scan 状态。
        const running = s.cycle_running !== undefined ? s.cycle_running : !!cur && cur.status === 'running'
        if (running) return
        clearInterval(timer)
        setScanning(false)
        refresh()
        // 广播扫描完成：镜像页 / 详情页据此自动刷新数据
        window.dispatchEvent(new Event(SCAN_DONE_EVENT))
      } catch {
        /* 单次轮询失败忽略，下一轮重试 */
      }
    }, 3000)
  }

  // 顶栏只留一眼能读完的摘要；完整描述放 title，避免长串文案挤占主内容区。
  const scanShort = lastScan
    ? lastScan.status === 'done'
      ? `${lastScan.images_checked} 镜像 / ${lastScan.updates_found} 更新`
      : scanStatusLabel(lastScan.status)
    : '暂无'
  const scanFull = lastScan
    ? `最近扫描：${fmtTime(lastScan.started_at)}${lastScan.status === 'done' ? ` · 已检查 ${lastScan.images_checked} 个镜像，发现 ${lastScan.updates_found} 处更新` : ` · ${scanStatusLabel(lastScan.status)}`}`
    : '最近扫描：暂无'

  return (
    <div className="flex h-dvh flex-col lg:flex-row">
      {/* 桌面侧边栏（仅 lg 显示） */}
      <aside className="hidden h-dvh shrink-0 flex-col gap-3 border-r border-zinc-100 bg-white px-5 py-7 dark:border-zinc-800 dark:bg-zinc-900 lg:flex lg:w-64">
        <div className="mb-2 flex items-center gap-2.5">
          <Logo className="h-9 w-9 shadow-bento" />
          <div>
            <div className="text-base font-bold leading-tight">Vigil</div>
            <div className="text-xs text-zinc-500 dark:text-zinc-400">Docker 镜像监控</div>
          </div>
        </div>

        <nav className="mt-2 flex flex-1 flex-col gap-1.5">
          {nav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              end={n.end}
              className={({ isActive }) =>
                `group flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm font-medium transition-colors ${
                  isActive
                    ? 'bg-zinc-900 text-white dark:bg-white dark:text-zinc-900'
                    : 'text-zinc-600 hover:bg-zinc-100 dark:text-zinc-300 dark:hover:bg-zinc-800'
                }`
              }
            >
              <n.icon />
              <span className="whitespace-nowrap">{n.label}</span>
              {n.to === '/notifications' && unread > 0 && (
                <span className="ml-auto rounded-full bg-amber-500 px-1.5 py-0.5 text-[10px] font-semibold text-white">
                  {unread}
                </span>
              )}
            </NavLink>
          ))}
        </nav>

        <button
          onClick={() => setHelpOpen(true)}
          className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
        >
          <HelpIcon />
          使用说明
        </button>
        <button
          onClick={toggle}
          className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
        >
          {theme === 'dark' ? <SunIcon /> : <MoonIcon />}
          {theme === 'dark' ? '浅色模式' : '深色模式'}
        </button>
        <button
          onClick={logout}
          className="flex items-center gap-3 rounded-xl px-3 py-2.5 text-sm text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
        >
          <LogoutIcon />
          退出登录
        </button>
      </aside>

      {/* 移动端顶部精简条（仅 <lg） */}
      <header className="sticky top-0 z-30 flex h-14 items-center justify-between border-b border-zinc-100 bg-white px-4 dark:border-zinc-800 dark:bg-zinc-900 lg:hidden">
        <div className="flex items-center gap-2.5">
          <Logo className="h-8 w-8 shadow-bento" />
          <div className="leading-tight">
            <div className="flex items-center gap-1.5 text-sm font-bold">
              Vigil
              {version && <span className="font-mono text-[10px] font-normal text-zinc-500 dark:text-zinc-400">{version}</span>}
            </div>
            <div className="text-[10px] text-zinc-500 dark:text-zinc-400" title={scanFull}>
              最近扫描 {lastScan ? fmtTime(lastScan.started_at) : '暂无'}
              {lastScan?.status === 'done' && lastScan.updates_found > 0 ? ` · ${lastScan.updates_found} 更新` : ''}
            </div>
          </div>
        </div>
        <div className="flex items-center gap-1.5">
          <button
            onClick={() => setHelpOpen(true)}
            className="flex h-11 w-11 items-center justify-center rounded-xl text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
            aria-label="使用说明"
          >
            <HelpIcon />
          </button>
          <button
            onClick={onScan}
            disabled={scanning}
            className="flex h-11 w-11 items-center justify-center rounded-xl text-zinc-500 transition-colors hover:bg-zinc-100 disabled:opacity-60 dark:text-zinc-400 dark:hover:bg-zinc-800"
            aria-label="立即扫描"
          >
            <RefreshIcon spin={scanning} />
          </button>
          <button
            onClick={toggle}
            className="flex h-11 w-11 items-center justify-center rounded-xl text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
            aria-label="切换主题"
          >
            {theme === 'dark' ? <SunIcon /> : <MoonIcon />}
          </button>
          <button
            onClick={logout}
            className="flex h-11 w-11 items-center justify-center rounded-xl text-zinc-500 transition-colors hover:bg-zinc-100 dark:text-zinc-400 dark:hover:bg-zinc-800"
            aria-label="退出登录"
          >
            <LogoutIcon />
          </button>
        </div>
      </header>

      {/* 主内容 */}
      <main className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden px-3 pb-20 pt-3 md:px-4 lg:px-5 lg:pb-4 lg:pt-4">
        <div className="mx-auto flex min-h-full w-full min-w-0 max-w-[1440px] flex-col">
          {/* 桌面：最近扫描 + 扫描/主题（移动端已在顶栏） */}
          <div className="mb-4 hidden shrink-0 items-center justify-between gap-3 rounded-2xl border border-zinc-100 bg-white px-4 py-2.5 dark:border-zinc-800 dark:bg-zinc-900 lg:flex">
            <div className="flex min-w-0 items-center gap-2 text-xs text-zinc-500 dark:text-zinc-400" title={scanFull}>
              <span
                className={`h-1.5 w-1.5 shrink-0 rounded-full ${lastScan?.status !== 'done' ? 'bg-zinc-300 dark:bg-zinc-600' : lastScan.updates_found > 0 ? 'bg-amber-500' : 'bg-emerald-500'}`}
                aria-hidden="true"
              />
              <span className="truncate">
                最近扫描 {lastScan ? fmtTime(lastScan.started_at) : '暂无'} · {scanShort}
              </span>
            </div>
            <div className="flex shrink-0 items-center gap-3">
              {version && <span className="font-mono text-[10px] text-zinc-500 dark:text-zinc-400" title="当前版本">{version}</span>}
              <button
                onClick={onScan}
                disabled={scanning}
                className="inline-flex h-10 items-center gap-3 rounded-xl bg-zinc-900 px-4 text-sm font-medium text-white transition-colors hover:bg-zinc-700 disabled:opacity-60 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200"
              >
                <RefreshIcon spin={scanning} />
                {scanning ? '扫描中…' : '立即扫描'}
              </button>
            </div>
          </div>

          <div className="min-h-0 min-w-0 flex-1">
            <Outlet context={{ refreshNotifs: refresh, navigate, dashboardRefresh: useAuth().dashboardRefresh }} />
          </div>
        </div>
      </main>

      {/* 移动端底部 6 项 Tab 栏（仅 <lg） */}
      <nav className="fixed inset-x-0 bottom-0 z-30 flex border-t border-zinc-100 bg-white pb-[env(safe-area-inset-bottom)] dark:border-zinc-800 dark:bg-zinc-900 lg:hidden">
        {nav.map((n) => (
          <NavLink
            key={n.to}
            to={n.to}
            end={n.end}
            className={({ isActive }) =>
              `group relative flex flex-1 flex-col items-center justify-center gap-1 py-2 min-h-[56px] text-[11px] font-medium transition-colors ${
                isActive
                  ? 'bg-blue-50/80 text-blue-600 dark:bg-blue-500/10 dark:text-blue-400'
                  : 'text-zinc-500 hover:bg-zinc-50 dark:text-zinc-400 dark:hover:bg-zinc-800/60'
              }`
            }
          >
            <span className="relative">
              <n.icon />
              {n.to === '/notifications' && unread > 0 && (
                <span className="absolute -right-2 -top-1.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-amber-500 px-1 text-[10px] font-semibold text-white">
                  {unread}
                </span>
              )}
            </span>
            {n.label}
          </NavLink>
        ))}
      </nav>

      <Drawer
        open={helpOpen}
        title="使用说明"
        description="按任务查看核心操作；关闭后回到当前页面。"
        onClose={() => setHelpOpen(false)}
      >
        <dl className="space-y-4 text-sm">
          <div>
            <dt className="font-medium text-zinc-900 dark:text-zinc-100">扫描与通知</dt>
            <dd className="mt-1 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
              按设置的计划定时检查镜像远端摘要，也可随时点顶栏「立即扫描」。摘要变化会生成更新通知；标为已读不会删除记录，「清空已读」用于归档。
            </dd>
          </div>
          <div>
            <dt className="font-medium text-zinc-900 dark:text-zinc-100">镜像</dt>
            <dd className="mt-1 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
              搜索或按状态筛选镜像，可设置检测模式、忽略某个镜像。点进详情可对比本地与远端摘要，并查看版本时间线。
            </dd>
          </div>
          <div>
            <dt className="font-medium text-zinc-900 dark:text-zinc-100">容器更新</dt>
            <dd className="mt-1 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
              勾选容器后可设为「仅通知」或「自动更新」；不勾选也能点「立即更新」手动重建。自动更新会停止旧容器并用原配置重建，期间服务短暂中断，失败自动回滚。
            </dd>
          </div>
          <div>
            <dt className="font-medium text-zinc-900 dark:text-zinc-100">快捷键</dt>
            <dd className="mt-1 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
              容器页按 <kbd className="rounded border border-zinc-200 px-1 font-mono text-[10px] dark:border-zinc-700">/</kbd> 聚焦搜索，按 <kbd className="rounded border border-zinc-200 px-1 font-mono text-[10px] dark:border-zinc-700">Esc</kbd> 清空搜索。
            </dd>
          </div>
          <div>
            <dt className="font-medium text-zinc-900 dark:text-zinc-100">安全边界</dt>
            <dd className="mt-1 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
              Vigil 需要挂载 Docker socket，其权限等价于宿主机 root。请仅在内网可信环境运行，不要把管理端直接暴露到公网。
            </dd>
          </div>
        </dl>
      </Drawer>
    </div>
  )
}

/* ---------- inline icons ---------- */
function GridIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <rect x="3" y="3" width="7" height="7" rx="1" /><rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" /><rect x="14" y="14" width="7" height="7" rx="1" />
    </svg>
  )
}
function ContainerIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <rect x="3" y="4" width="18" height="6" rx="1.5" /><rect x="3" y="14" width="18" height="6" rx="1.5" />
      <path d="M7 7h.01M7 17h.01M11 7h6M11 17h6" />
    </svg>
  )
}
function ImagesIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M12 2 2 7l10 5 10-5-10-5Z" /><path d="m2 12 10 5 10-5" /><path d="m2 17 10 5 10-5" />
    </svg>
  )
}
function BellIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9" /><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0" />
    </svg>
  )
}
function SunIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
    </svg>
  )
}
function MoonIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M21 12.8A9 9 0 1 1 11.2 3a7 7 0 0 0 9.8 9.8Z" />
    </svg>
  )
}
function RefreshIcon({ spin }) {
  return (
    <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" className={spin ? 'animate-spin' : ''}>
      <path d="M21 12a9 9 0 1 1-2.6-6.4" /><path d="M21 3v6h-6" />
    </svg>
  )
}
function GearIcon() {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="12" r="3" />
      <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z" />
    </svg>
  )
}
function LogoutIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" />
      <polyline points="16 17 21 12 16 7" />
      <line x1="21" y1="12" x2="9" y2="12" />
    </svg>
  )
}
function HelpIcon() {
  return (
    <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
      <circle cx="12" cy="12" r="9" />
      <path d="M9.5 9a2.5 2.5 0 0 1 4.5 1.5c0 1.5-2 2-2 3.5" />
      <path d="M12 17h.01" />
    </svg>
  )
}
