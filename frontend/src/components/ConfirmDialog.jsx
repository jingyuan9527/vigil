import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'

// 统一移除/危险操作的二次确认对话框（规范 §2.10 / 规则 J）。
// 桌面：居中模态；移动端（<sm）：底部抽屉（bottom sheet），带安全区 padding。
// 键盘：Esc 取消；打开后焦点落在首个输入框（有 children 时）或主按钮，
// Enter 由浏览器原生触发当前焦点控件，不全局劫持 —— 避免焦点在「取消」上时 Enter 却执行了确认。
export default function ConfirmDialog({
  open,
  title,
  description,
  confirmText = '确认',
  cancelText = '取消',
  danger = false,
  confirmDisabled = false,
  children,
  onConfirm,
  onCancel,
}) {
  const dialogRef = useRef(null)
  const confirmRef = useRef(null)
  const onCancelRef = useRef(onCancel)

  useEffect(() => {
    onCancelRef.current = onCancel
  }, [onCancel])

  useEffect(() => {
    if (!open) return
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const raf = requestAnimationFrame(() => {
      const field = dialogRef.current?.querySelector('input, select, textarea')
      ;(field || confirmRef.current)?.focus()
    })

    const onKey = (e) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        onCancelRef.current?.()
        return
      }
      if (e.key !== 'Tab') return
      // 焦点限制在对话框内（按钮与表单控件）
      const nodes = dialogRef.current?.querySelectorAll(
        'button, input, select, textarea, a[href], [tabindex]:not([tabindex="-1"])',
      )
      if (!nodes?.length) return
      const first = nodes[0]
      const last = nodes[nodes.length - 1]
      if (e.shiftKey && document.activeElement === first) {
        e.preventDefault()
        last.focus()
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault()
        first.focus()
      }
    }

    document.addEventListener('keydown', onKey)
    return () => {
      cancelAnimationFrame(raf)
      document.removeEventListener('keydown', onKey)
      document.body.style.overflow = prevOverflow
    }
  }, [open])

  if (!open) return null

  return createPortal(
    <div className="fixed inset-0 z-50 flex items-end justify-center sm:items-center">
      <div className="absolute inset-0 bg-black/40" onClick={onCancel} aria-hidden="true" />
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-label={title}
        aria-describedby={description ? 'confirm-dialog-description' : undefined}
        tabIndex={-1}
        className="relative z-10 w-full rounded-t-2xl border border-zinc-100 bg-white p-6 pb-[calc(1.5rem+env(safe-area-inset-bottom))] shadow-bento outline-none dark:border-zinc-800 dark:bg-zinc-900 sm:max-w-sm sm:rounded-2xl"
      >
        <h3 className="text-lg font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">{title}</h3>
        {description && (
          <p id="confirm-dialog-description" className="mt-2 text-sm leading-relaxed text-zinc-500 dark:text-zinc-400">{description}</p>
        )}
        {children}
        <div className="mt-6 flex gap-3">
          <button
            type="button"
            onClick={onCancel}
            className="min-h-11 flex-1 rounded-xl border border-zinc-200 py-2.5 text-sm font-medium text-zinc-700 transition-colors hover:bg-zinc-50 active:scale-95 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
          >
            {cancelText}
          </button>
          <button
            ref={confirmRef}
            type="button"
            onClick={onConfirm}
            disabled={confirmDisabled}
            className={`min-h-11 flex-1 rounded-xl py-2.5 text-sm font-medium text-white transition-colors focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50 active:scale-95 ${
              danger
                ? 'bg-rose-500 hover:bg-rose-600'
                : 'bg-zinc-900 hover:bg-zinc-700 dark:bg-white dark:text-zinc-900 dark:hover:bg-zinc-200'
            }`}
          >
            {confirmText}
          </button>
        </div>
      </div>
    </div>,
    document.body,
  )
}
