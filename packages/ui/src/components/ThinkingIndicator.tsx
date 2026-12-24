import { tr } from '../i18n';
import { useId } from 'react';
import { cx } from './ui';

/**
 * Lunaris 专属「月相双星轨」思考标识（GPU 合成 transform / opacity，无主线程 JS 逐帧重绘）。
 * - 外环：极淡月轨微呼吸 + 缓速逆旋
 * - 核心：暖陶土月牙内核柔幅起伏
 * - 双星：主/伴星以变速开普勒缓动沿轨滑行
 * - 减少动效模式自动降级为温和静态月牙轻呼吸
 */
export function ThinkingMark({
  size = 18,
  className,
}: {
  size?: number;
  className?: string;
}) {
  const maskId = useId();
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      aria-hidden="true"
      className={cx('lx-orbit-mark shrink-0 select-none overflow-visible', className)}
    >
      <defs>
        <mask id={maskId}>
          <rect width="24" height="24" fill="black" />
          <circle cx="12" cy="12" r="5.3" fill="white" />
          <circle cx="14.5" cy="10.2" r="4.15" fill="black" />
        </mask>
      </defs>

      {/* 外环微光轨道 */}
      <g className="lx-orbit-ring">
        <circle
          cx="12"
          cy="12"
          r="8.7"
          stroke="var(--lx-accent)"
          strokeWidth="1.4"
          strokeLinecap="round"
          strokeDasharray="14 8 4 8"
          opacity="0.42"
        />
      </g>

      {/* 中央月相内核 */}
      <g className="lx-orbit-core">
        <circle cx="12" cy="12" r="5.3" fill="var(--lx-accent)" mask={`url(#${maskId})`} />
      </g>

      {/* 双星沿轨流转 */}
      <g className="lx-orbit-sat">
        <circle cx="12" cy="3.3" r="2.25" fill="var(--lx-accent)" />
        <circle cx="19.1" cy="17.0" r="1.4" fill="var(--lx-accent)" opacity="0.56" />
      </g>
    </svg>
  );
}

/** 伴随思考态的克制月光扫掠文字（纯单色明暗扫光，无彩虹渐变；减少动效时静态展示）。 */
export function ThinkingLabel({
  children,
  active = true,
  className,
}: {
  children: React.ReactNode;
  active?: boolean;
  className?: string;
}) {
  return (
    <span className={cx(active && 'lx-think-shimmer', className)}>
      {children}
    </span>
  );
}

/** 等待首字输出 / 主动思考时的组合指示器。 */
export function ThinkingIndicator({
  label = tr('思考中…'),
  size = 18,
  className,
}: {
  label?: string;
  size?: number;
  className?: string;
}) {
  return (
    <span
      role="status"
      aria-label={label}
      className={cx('inline-flex items-center gap-2 py-1 text-sm text-[var(--lx-text-2)] select-none', className)}
    >
      <ThinkingMark size={size} />
      <ThinkingLabel active>{label}</ThinkingLabel>
    </span>
  );
}
