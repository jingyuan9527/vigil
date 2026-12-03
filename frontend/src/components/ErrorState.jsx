import BentoCard from './BentoCard'
import Icon from './Icon'
import { BTN_SECONDARY } from './ui'

// 统一错误态：与空态（BentoCard 居中文案）同构，可选重试。
// 页面数据加载失败时必须呈现此态，禁止 catch 后静默让用户面对永久转圈或空页面。
export default function ErrorState({ message = '加载失败，请稍后重试', onRetry }) {
  return (
    <BentoCard className="py-10 text-center">
      <div className="mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-rose-50 text-rose-400 dark:bg-rose-500/10 dark:text-rose-400/80">
        <Icon name="alert" size={22} />
      </div>
      <p className="mt-4 text-sm font-medium text-zinc-600 dark:text-zinc-300">{message}</p>
      {onRetry && (
        <button
          onClick={onRetry}
          className={`${BTN_SECONDARY} mt-4`}
        >
          重试
        </button>
      )}
    </BentoCard>
  )
}
