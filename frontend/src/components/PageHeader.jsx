// 统一页头：高密度工作台里标题只做定位，不占大块垂直空间；
// 操作区与标题同一行，窄屏自动换行，避免每页再写一套 h1 + 描述。
export default function PageHeader({ title, description, actions }) {
  return (
    <div className="flex shrink-0 flex-wrap items-end justify-between gap-2">
      <div className="min-w-0">
        <h1 className="text-lg font-semibold tracking-tight text-zinc-900 dark:text-zinc-100 md:text-xl">{title}</h1>
        {description && <p className="mt-0.5 text-xs text-zinc-500 dark:text-zinc-400">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}
