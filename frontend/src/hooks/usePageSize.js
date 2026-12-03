import { useEffect, useState } from 'react'

// 每页条数随视口高度自适应：保证列表与其分页条在一屏内完整可见，
// 避免固定 20 条导致必须上下滚动才能翻页。
// rowHeight：单条记录在桌面端的高度（px）；chrome：页头/工具栏/分页等固定占位。
// 窄屏行会换行，用 mobileScale 放大单行高度估算。
export default function usePageSize({ rowHeight = 48, chrome = 300, min = 6, max = 20, mobileScale = 1.35 } = {}) {
  const compute = () => {
    if (typeof window === 'undefined') return min
    const narrow = window.innerWidth < 640
    const row = rowHeight * (narrow ? mobileScale : 1)
    const usable = window.innerHeight - chrome
    return Math.max(min, Math.min(max, Math.floor(usable / row)))
  }

  const [size, setSize] = useState(compute)

  useEffect(() => {
    const onResize = () => setSize(compute())
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rowHeight, chrome, min, max, mobileScale])

  return size
}
