// Bento 卡片容器：强制 rounded-2xl + 边框 + 阴影，支持跨网格尺寸。
// 默认带 group，使卡片内图标可通过 group-hover 联动（规范 §1.6）。
// interactive 仅用于整卡可点击的场景；表单/说明卡保持默认，避免 hover 位移造成误点。
export default function BentoCard({ className = '', span = '', interactive = false, children, as: Tag = 'div', ...rest }) {
  const spanClass = span === 'lg' ? 'bento-lg' : span === 'wide' ? 'bento-wide' : span === 'tall' ? 'bento-tall' : ''
  return (
    <Tag
      className={`bento-card group p-4 md:p-6 ${spanClass} ${className}`}
      data-interactive={interactive ? 'true' : undefined}
      {...rest}
    >
      {children}
    </Tag>
  )
}
