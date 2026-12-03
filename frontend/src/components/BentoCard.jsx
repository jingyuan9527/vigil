// 卡片只承载真正独立的区块；紧凑内边距让一屏显示更多真实数据。
// 默认带 group，使卡片内图标可通过 group-hover 联动；interactive 仅保留语义标记，不再做整卡位移。
export default function BentoCard({ className = '', span = '', interactive = false, children, as: Tag = 'div', ...rest }) {
  const spanClass = span === 'lg' ? 'bento-lg' : span === 'wide' ? 'bento-wide' : span === 'tall' ? 'bento-tall' : ''
  return (
    <Tag
      className={`bento-card group p-3 md:p-4 ${spanClass} ${className}`}
      data-interactive={interactive ? 'true' : undefined}
      {...rest}
    >
      {children}
    </Tag>
  )
}
