import { useCallback, useEffect, useMemo, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { api, fmtTime, fmtShort, shortDigest, SCAN_DONE_EVENT } from '../api/client'
import BentoCard from '../components/BentoCard'
import Spinner from '../components/Spinner'
import ErrorState from '../components/ErrorState'
import Switch from '../components/Switch'
import ConfirmDialog from '../components/ConfirmDialog'
import { useToast } from '../components/Toast'

const INPUT_CLS =
  'rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-2 text-sm text-zinc-900 outline-none transition-all focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100'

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

function StateBadge({ state }) {
  const tone =
    state === 'running'
      ? 'bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400'
      : state === 'missing'
        ? 'bg-amber-50 text-amber-600 dark:bg-amber-500/10 dark:text-amber-400'
        : 'bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400'
  return <span className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${tone}`}>{STATE_LABELS[state] || state}</span>
}

function ImageStatusBadge({ status }) {
  const tone =
    status === 'update-available' || status === 'stale'
      ? 'bg-amber-50 text-amber-600 dark:bg-amber-500/10 dark:text-amber-400'
      : status === 'up-to-date'
        ? 'bg-emerald-50 text-emerald-600 dark:bg-emerald-500/10 dark:text-emerald-400'
        : 'bg-zinc-100 text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400'
  const label =
    status === 'update-available' ? '有新版本' : status === 'stale' ? '检测过期' : status === 'up-to-date' ? '已最新' : '未知'
  return <span className={`rounded-full px-2 py-0.5 text-[10px] font-medium ${tone}`}>{label}</span>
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

export default function Monitor() {
  const toast = useToast()
  const navigate = useNavigate()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [data, setData] = useState(null)
  const [updates, setUpdates] = useState([])
  const [draft, setDraft] = useState({})
  const [saved, setSaved] = useState({})
  const [search, setSearch] = useState('')
  const [saving, setSaving] = useState(false)
  const [confirmName, setConfirmName] = useState('')
  const [pendingUpdate, setPendingUpdate] = useState('')
  const [confirmOrphan, setConfirmOrphan] = useState(null) // 待移除的孤立镜像
  const [newRef, setNewRef] = useState('')
  const [adding, setAdding] = useState(false)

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
      console.error('load monitor failed', e)
      setError('监控列表加载失败，请检查 Docker 连接或稍后重试')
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

  // 自动更新进行中时轻量轮询
  useEffect(() => {
    if (!data?.updating) return undefined
    const t = setInterval(() => load(false), 5000)
    return () => clearInterval(t)
  }, [data?.updating, load])

  const dirty = useMemo(() => targetsKey(draft) !== targetsKey(saved), [draft, saved])
  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    const list = data?.containers || []
    if (!q) return list
    return list.filter((c) => c.name.toLowerCase().includes(q) || (c.image || '').toLowerCase().includes(q))
  }, [data, search])
  const orphanFiltered = useMemo(() => {
    const q = search.trim().toLowerCase()
    const list = data?.orphan_images || []
    if (!q) return list
    return list.filter((o) => o.reference.toLowerCase().includes(q))
  }, [data, search])

  const toggle = (name, on) => {
    setDraft((prev) => {
      const next = { ...prev }
      if (on) next[name] = 'notify'
      else delete next[name]
      return next
    })
  }

  const setMode = (name, mode) => setDraft((prev) => ({ ...prev, [name]: mode }))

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

  const startUpdate = async () => {
    const name = confirmName
    setConfirmName('')
    if (!name) return
    setPendingUpdate(name)
    try {
      await api.updateContainer(name)
      toast('info', `${name} 已开始更新，完成后可在下方查看记录`)
      setTimeout(() => load(false), 1500)
    } catch (e) {
      console.error('start container update failed', e)
      toast('error', e?.message || '启动更新失败，请确认没有扫描正在进行')
    } finally {
      setTimeout(() => setPendingUpdate(''), 2000)
    }
  }

  const onToggleIgnore = async (img) => {
    try {
      await api.setIgnored(img.id, !img.ignored)
      await load(false)
      toast('success', img.ignored ? '已恢复该镜像的更新检测' : '已忽略该镜像（跳过全部检测）')
    } catch (e) {
      toast('error', e?.message || '操作失败，请重试')
    }
  }

  const onRemoveOrphan = async (id) => {
    try {
      await api.removeImage(id)
      setConfirmOrphan(null)
      await load(false)
      toast('success', '已移除该镜像')
    } catch {
      setConfirmOrphan(null)
      toast('error', '移除失败，请重试')
    }
  }

  const onAdd = async (e) => {
    e.preventDefault()
    if (!newRef.trim()) return
    setAdding(true)
    try {
      await api.addImage(newRef.trim())
      setNewRef('')
      await load(false)
      toast('success', `已添加监控：${newRef.trim()}`)
    } catch {
      toast('error', '添加失败，请确认引用格式（如 nginx:latest）')
    } finally {
      setAdding(false)
    }
  }

  if (loading) return <Spinner label="加载监控列表…" />
  if (error && !data) return <ErrorState message={error} onRetry={() => load()} />

  const orphanObj = orphanFiltered.find((o) => o.id === confirmOrphan)

  return (
    <div className="flex h-full flex-col gap-4 overflow-hidden">
      <div className="flex shrink-0 flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-2xl font-bold tracking-tight text-zinc-900 dark:text-zinc-100 md:text-3xl">监控</h1>
          <p className="mt-1 text-sm text-zinc-500 dark:text-zinc-400">
            以容器为单位的镜像更新监控：版本状态、更新模式、手动更新都在一处。
          </p>
        </div>
        <form onSubmit={onAdd} className="flex min-w-0 items-center gap-2.5">
          <input
            value={newRef}
            onChange={(e) => setNewRef(e.target.value)}
            placeholder="添加镜像引用，如 redis:7"
            className="min-w-0 flex-1 rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-2 text-sm outline-none transition-all focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20 sm:w-56 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100"
          />
          <button disabled={adding} className="shrink-0 rounded-xl bg-zinc-900 px-4 py-2 text-sm font-medium text-white transition-colors hover:bg-zinc-700 disabled:opacity-60 active:scale-95 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200">
            {adding ? '添加中…' : '添加'}
          </button>
        </form>
      </div>

      <div className="min-h-0 flex-1 space-y-4 overflow-y-auto px-1 pb-1">
        {data?.docker_available === false && (
          <BentoCard span="wide" className="border-amber-200 bg-amber-50/60 dark:border-amber-500/20 dark:bg-amber-500/5">
            <div className="text-sm font-medium text-amber-700 dark:text-amber-300">未连接 Docker</div>
            <p className="mt-1 text-xs leading-relaxed text-amber-600/90 dark:text-amber-400/80">
              Vigil 需要挂载 /var/run/docker.sock 才能列举和重建容器。已保存的目标仍会保留，Docker 恢复后自动生效。
            </p>
          </BentoCard>
        )}

        {/* 容器监控主体 */}
        <BentoCard span="wide">
          <div className="flex flex-wrap items-center gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">容器</h2>
                {dirty && <span className="rounded-full bg-amber-50 px-2 py-0.5 text-[10px] font-semibold text-amber-600 dark:bg-amber-500/10 dark:text-amber-400">已修改</span>}
                {data?.updating && <span className="rounded-full bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-600 dark:bg-blue-500/10 dark:text-blue-400">自动更新中</span>}
              </div>
              <p className="mt-0.5 text-xs text-zinc-400 dark:text-zinc-500">勾选即监控该容器；默认仅通知，切到自动更新才会重建。</p>
              {!data?.self_container && (
                <p className="mt-1 text-[11px] text-amber-600 dark:text-amber-400">无法识别 Vigil 自身容器，自动更新已禁用（仅保留通知）。</p>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <input
                type="search"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="搜索容器名或镜像"
                className={`${INPUT_CLS} w-full sm:w-56`}
                aria-label="搜索容器"
              />
              <button
                type="button"
                onClick={() => load(!dirty)}
                className="h-10 rounded-xl border border-zinc-200 px-3 text-sm font-medium text-zinc-600 transition-colors hover:bg-zinc-50 active:scale-95 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
              >
                刷新
              </button>
              <button
                type="button"
                onClick={save}
                disabled={saving || !dirty}
                className="h-10 rounded-xl bg-zinc-900 px-4 text-sm font-medium text-white transition-colors hover:bg-zinc-700 disabled:cursor-not-allowed disabled:opacity-50 active:scale-95 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200"
              >
                {saving ? '保存中…' : '保存配置'}
              </button>
            </div>
          </div>

          <div className="mt-2">
            {filtered.length === 0 ? (
              <div className="py-12 text-center">
                <p className="text-sm font-medium text-zinc-600 dark:text-zinc-300">{data?.docker_available ? '没有匹配的容器' : 'Docker 容器列表不可用'}</p>
                <p className="mt-1 text-xs text-zinc-400 dark:text-zinc-500">{data?.docker_available ? '换个关键词，或清空搜索条件。' : '确认 vigil 容器已挂载 Docker socket。'}</p>
              </div>
            ) : (
              filtered.map((c) => {
                const selected = !!draft[c.name]
                const disabled = c.self || !data?.docker_available
                const img = c.image_info
                return (
                  <div key={c.name} className="flex flex-col gap-3 border-t border-zinc-100 py-4 first:border-t-0 dark:border-zinc-800">
                    <div className="flex flex-col gap-3 sm:flex-row sm:items-center">
                      <div className="flex min-w-0 flex-1 items-start gap-3">
                        <Switch size="sm" checked={selected} disabled={disabled} onChange={(v) => toggle(c.name, v)} label={`监控 ${c.name}`} />
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="truncate text-sm font-medium text-zinc-900 dark:text-zinc-100">{c.name}</span>
                            {c.self && <span className="rounded-full bg-blue-50 px-2 py-0.5 text-[10px] font-semibold text-blue-600 dark:bg-blue-500/10 dark:text-blue-400">Vigil 自身</span>}
                            <StateBadge state={c.state} />
                            {img && <ImageStatusBadge status={img.status} />}
                            {img?.ignored && <span className="rounded-full bg-zinc-100 px-2 py-0.5 text-[10px] font-medium text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">已忽略</span>}
                          </div>
                          <div className="mt-1 truncate text-xs text-zinc-400 dark:text-zinc-500">
                            {c.image || '镜像未知'} · {c.status || '—'}
                          </div>
                          {img && (
                            <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-zinc-400 dark:text-zinc-500">
                              <span>本地 {shortDigest(img.local_digest)}</span>
                              <span>远端 {shortDigest(img.remote_digest)}</span>
                              {img.last_check && <span>扫描于 {fmtShort(img.last_check)}</span>}
                            </div>
                          )}
                          {c.last_update && (
                            <div className="mt-1 text-[11px] text-zinc-400 dark:text-zinc-500">
                              最近一次：{statusLabel(c.last_update.status)} · {fmtTime(c.last_update.started_at)}
                            </div>
                          )}
                          {selected && draft[c.name] === 'auto' && (
                            <div className="mt-1 text-[11px] text-blue-600 dark:text-blue-400">自动更新：下次扫描时停止并重建该容器</div>
                          )}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-2 sm:justify-end">
                        {selected && (
                          <div className="flex rounded-lg bg-zinc-100 p-0.5 dark:bg-zinc-800" role="group" aria-label={`${c.name} 更新模式`}>
                            {[{ key: 'notify', label: '仅通知' }, { key: 'auto', label: '自动更新' }].map((m) => (
                              <button
                                key={m.key}
                                type="button"
                                onClick={() => setMode(c.name, m.key)}
                                aria-pressed={draft[c.name] === m.key}
                                disabled={m.key === 'auto' && !data?.self_container}
                                className={`rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-40 ${draft[c.name] === m.key ? 'bg-white text-zinc-900 shadow-sm dark:bg-zinc-700 dark:text-white' : 'text-zinc-500 hover:text-zinc-800 dark:text-zinc-400 dark:hover:text-zinc-200'}`}
                              >
                                {m.label}
                              </button>
                            ))}
                          </div>
                        )}
                        {img && (
                          <button
                            type="button"
                            onClick={() => navigate('/compare?id=' + img.id)}
                            className="h-11 rounded-lg border border-zinc-200 px-3 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 disabled:cursor-not-allowed disabled:opacity-40 active:scale-95 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800 sm:h-9"
                          >
                            对比
                          </button>
                        )}
                        {img && (
                          <button
                            type="button"
                            onClick={() => onToggleIgnore(img)}
                            title={img.ignored ? '恢复该镜像的全部检测' : '忽略后跳过全部检测'}
                            className="h-11 rounded-lg border border-zinc-200 px-3 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 disabled:cursor-not-allowed disabled:opacity-40 active:scale-95 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800 sm:h-9"
                          >
                            {img.ignored ? '恢复' : '忽略'}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => setConfirmName(c.name)}
                          disabled={!selected || disabled || c.state !== 'running' || pendingUpdate === c.name}
                          className="h-11 rounded-lg border border-zinc-200 px-4 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 disabled:cursor-not-allowed disabled:opacity-40 active:scale-95 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800 sm:h-9 sm:px-3"
                        >
                          {pendingUpdate === c.name ? '启动中…' : '立即更新'}
                        </button>
                      </div>
                    </div>
                  </div>
                )
              })
            )}
          </div>
        </BentoCard>

        {/* 孤立镜像引用（未被容器使用的监控项） */}
        {orphanFiltered.length > 0 && (
          <BentoCard span="wide">
            <div className="flex items-center justify-between gap-3">
              <div>
                <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">镜像引用（未用于容器）</h2>
                <p className="mt-0.5 text-xs text-zinc-400 dark:text-zinc-500">手动添加或本地存在但未被任何容器引用的镜像，仅做版本监控。</p>
              </div>
              <Link to="/images" className="text-xs font-medium text-blue-600 hover:underline dark:text-blue-400">管理镜像列表</Link>
            </div>
            <div className="mt-2">
              {orphanFiltered.map((o) => (
                <div key={o.id} className="flex flex-wrap items-center gap-3 border-t border-zinc-100 py-3 first:border-t-0 dark:border-zinc-800">
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="truncate text-sm font-medium text-zinc-900 dark:text-zinc-100" title={o.reference}>{o.reference}</span>
                      <ImageStatusBadge status={o.status} />
                      {o.ignored && <span className="rounded-full bg-zinc-100 px-2 py-0.5 text-[10px] font-medium text-zinc-500 dark:bg-zinc-800 dark:text-zinc-400">已忽略</span>}
                    </div>
                    <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-zinc-400 dark:text-zinc-500">
                      <span>本地 {shortDigest(o.local_digest)}</span>
                      <span>远端 {shortDigest(o.remote_digest)}</span>
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <button type="button" onClick={() => navigate('/compare?id=' + o.id)} className="h-9 rounded-lg border border-zinc-200 px-3 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800">对比</button>
                    <button type="button" onClick={() => onToggleIgnore(o)} className="h-9 rounded-lg border border-zinc-200 px-3 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800">{o.ignored ? '恢复' : '忽略'}</button>
                    <button type="button" onClick={() => setConfirmOrphan(o.id)} className="h-9 rounded-lg border border-zinc-200 px-3 text-xs text-zinc-400 transition-colors hover:border-rose-200 hover:bg-rose-50 hover:text-rose-500 dark:border-zinc-700 dark:hover:border-rose-800 dark:hover:bg-rose-500/10 dark:hover:text-rose-400">移除</button>
                  </div>
                </div>
              ))}
            </div>
          </BentoCard>
        )}

        {/* 更新记录 */}
        <BentoCard span="wide">
          <div className="flex items-center justify-between gap-3">
            <div>
              <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">更新记录</h2>
              <p className="mt-0.5 text-xs text-zinc-400 dark:text-zinc-500">最近 50 次容器更新尝试；仅通知模式不会产生记录。</p>
            </div>
            <span className="text-xs text-zinc-400 dark:text-zinc-500">{updates.length} 条</span>
          </div>
          {updates.length === 0 ? (
            <div className="py-10 text-center text-sm text-zinc-400 dark:text-zinc-500">还没有容器更新记录。</div>
          ) : (
            <div className="mt-2">
              {updates.map((u) => (
                <div key={u.id} className="border-t border-zinc-100 py-3 first:border-t-0 dark:border-zinc-800">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${statusTone(u.status)}`}>{statusLabel(u.status)}</span>
                    <span className="text-sm font-medium text-zinc-800 dark:text-zinc-200">{u.container_name}</span>
                    <span className="truncate text-xs text-zinc-400 dark:text-zinc-500">{u.image_ref || '—'}</span>
                    <span className="ml-auto text-[11px] text-zinc-400 dark:text-zinc-500">{fmtTime(u.started_at)}</span>
                  </div>
                  <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-zinc-400 dark:text-zinc-500">
                    <span>旧摘要 {shortDigest(u.old_digest)}</span>
                    <span>新摘要 {shortDigest(u.new_digest)}</span>
                    {u.finished_at && <span>完成 {fmtTime(u.finished_at)}</span>}
                  </div>
                  {u.error && (
                    <p className={`mt-1 break-words text-xs ${u.status === 'failed' || u.status === 'rolled-back' ? 'text-rose-500 dark:text-rose-400' : 'text-zinc-400 dark:text-zinc-500'}`}>
                      {u.error}
                    </p>
                  )}
                </div>
              ))}
            </div>
          )}
        </BentoCard>

        <BentoCard span="wide">
          <h2 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">安全说明</h2>
          <ul className="mt-2 space-y-1.5 text-xs leading-relaxed text-zinc-500 dark:text-zinc-400">
            <li>· 自动更新会停止旧容器并用原配置重建，期间服务会短暂中断。</li>
            <li>· 新建、启动或健康检查失败时会删除新容器并恢复旧容器；仍失败会推送告警。</li>
            <li>· 旧镜像清理默认关闭，可在<Link to="/settings" className="mx-1 text-blue-600 hover:underline dark:text-blue-400">设置</Link>中开启。</li>
            <li>· Docker socket 具备宿主机 root 等价权限，请仅在内网可信环境使用。</li>
          </ul>
        </BentoCard>
      </div>

      <ConfirmDialog
        open={!!confirmName}
        title={`立即更新 ${confirmName}？`}
        description="Vigil 会拉取最新镜像、停止并重建该容器，期间服务会短暂中断；失败时会自动回滚。"
        confirmText="开始更新"
        danger
        onCancel={() => setConfirmName('')}
        onConfirm={startUpdate}
      />
      <ConfirmDialog
        open={confirmOrphan !== null}
        title="移除镜像"
        description={orphanObj ? `确定要将「${orphanObj.reference}」从监控中移除吗？此操作不可撤销。` : '确定要移除该镜像吗？'}
        confirmText="确认移除"
        danger
        onCancel={() => setConfirmOrphan(null)}
        onConfirm={() => confirmOrphan !== null && onRemoveOrphan(confirmOrphan)}
      />
    </div>
  )
}
