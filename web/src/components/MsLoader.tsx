// 活动指示器统一入口：样式与动效在 styles.css 的 ms-ld-*（改自 uiverse.io，MIT）。
// label 经 role="img" 提供给读屏；reduced-motion 时由 CSS 呈现静态形态。
export type MsLoaderKind = 'ring' | 'dots' | 'sweep' | 'wave';

export function MsLoader({ kind, small = false, label }: { kind: MsLoaderKind; small?: boolean; label: string }) {
  if (kind === 'ring') {
    return (
      <svg
        className={`ms-ld-ring${small ? ' ms-ld-ring--sm' : ''}`}
        viewBox="25 25 50 50"
        role="img"
        aria-label={label}
      >
        <circle r="20" cy="50" cx="50" />
      </svg>
    );
  }
  if (kind === 'dots') {
    return (
      <span className="ms-ld-dots" role="img" aria-label={label}>
        <i />
        <i />
        <i />
      </span>
    );
  }
  if (kind === 'sweep') {
    return <span className="ms-ld-sweep" role="img" aria-label={label} />;
  }
  return (
    <span className="ms-ld-wave" role="img" aria-label={label}>
      <i />
      <i />
      <i />
      <i />
    </span>
  );
}
