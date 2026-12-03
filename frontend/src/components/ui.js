// 公共 UI 样式常量：输入框 / 按钮 / 状态排序，供各页面与组件复用，避免重复定义。

// 输入框基础（不含宽度；紧凑输入框可自行指定 w-28 / w-32 等）
export const FIELD_BASE =
  'rounded-xl border border-zinc-200 bg-zinc-50 px-3 py-2.5 text-sm text-zinc-900 outline-none transition-all focus:border-blue-500 focus:ring-2 focus:ring-blue-500/20 disabled:cursor-not-allowed disabled:opacity-60 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100'
// 输入框（含 w-full；特殊宽度由调用方覆盖，如 sm:w-56）
export const INPUT_CLS = `w-full ${FIELD_BASE}`
export const INPUT_ERR_CLS = 'border-rose-400 focus:border-rose-500 focus:ring-rose-500/20'

// 按钮基础（移动端 44px 触控高度，桌面收紧到 36px）
export const BTN_BASE =
  'inline-flex items-center justify-center gap-1.5 rounded-xl text-sm font-medium transition-colors active:scale-95 disabled:cursor-not-allowed disabled:opacity-60'
export const BTN_SECONDARY = `${BTN_BASE} h-11 px-4 sm:h-9 sm:px-3.5 border border-zinc-200 text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800`
export const BTN_PRIMARY = `${BTN_BASE} min-h-[44px] px-5 py-2.5 bg-zinc-900 text-white hover:bg-zinc-700 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200`
export const BTN_DANGER = `${BTN_BASE} h-11 px-4 sm:h-9 sm:px-3.5 border border-rose-200 text-rose-600 hover:bg-rose-50 dark:border-rose-900/50 dark:text-rose-400 dark:hover:bg-rose-950/30`

// 高密度列表：用分隔线与对齐分组，不靠卡片和阴影。
export const DENSE_ROW = 'flex items-center gap-3 border-b border-zinc-100 px-3 py-2 last:border-b-0 dark:border-zinc-800'
export const ICON_BTN = 'inline-flex h-11 items-center justify-center rounded-lg border border-zinc-200 px-2 text-xs font-medium text-zinc-600 transition-colors hover:bg-zinc-50 disabled:cursor-not-allowed disabled:opacity-40 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800 sm:h-8'

// 镜像状态排序优先级：有更新 > 未知 > 已是最新 > 缺失
export const STATUS_ORDER = { 'update-available': 0, unknown: 1, 'up-to-date': 2, stale: 3 }
