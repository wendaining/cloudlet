import { Check, MessageSquareText, Play } from 'lucide-react';
import styles from './brand.module.css';

export function Brand() {
  return (
    <span className={styles.brand}>
      <svg width="31" height="31" viewBox="0 0 36 36" aria-hidden="true">
        <path
          d="M10.4 27.5C1.9 27.5 1 15 9.4 13.5C10.9 3.1 25.4 3.6 26.8 13.5C35.9 14.7 35.1 27.5 26.1 27.5H10.4Z"
          fill="#5256dc"
        />
        <path
          d="M7.8 21.5H13.5C16.2 21.5 16.5 15.5 19.7 15.5H23.6M17 18.5C19 19.1 19.4 23.1 22.2 23.1H26.9"
          stroke="white"
          strokeWidth="2.25"
          strokeLinecap="round"
          fill="none"
        />
        <circle cx="8.5" cy="21.5" r="2" fill="white" />
        <circle cx="24" cy="15.5" r="2" fill="white" />
        <circle cx="27" cy="23.1" r="2" fill="white" />
      </svg>
      Cloudlet
    </span>
  );
}

export function Flight() {
  return (
    <div className={styles.visual} aria-hidden="true">
      <svg
        className={styles.waves}
        viewBox="0 0 780 680"
        preserveAspectRatio="xMidYMid slice"
      >
        <defs>
          <linearGradient id="ribbon" x1="0" x2="1" y1=".5" y2=".5">
            <stop stopColor="#a1d9fb" />
            <stop offset=".44" stopColor="#5a56eb" />
            <stop offset=".74" stopColor="#8a83fa" />
            <stop offset="1" stopColor="#5c86ee" />
          </linearGradient>
          <pattern
            id="dots"
            patternUnits="userSpaceOnUse"
            width="24"
            height="24"
          >
            <circle cx="1" cy="1" r=".9" fill="#b6bceb" />
          </pattern>
        </defs>
        <rect width="780" height="680" fill="url(#dots)" opacity=".48" />
        <g fill="none" stroke="url(#ribbon)" strokeWidth="1.25">
          {Array.from({ length: 66 }, (_, i) => (
            <path
              key={i}
              opacity={0.18 + i * 0.008}
              d={`M-40 ${510 + i * 1.4} C140 ${550 - i * 5} 204 ${110 + i * 5.7} 385 ${335 + i * 1.6} S670 ${190 - i * 2.6} 836 ${360 - i * 3.7}`}
            />
          ))}
        </g>
        <g fill="none" stroke="#7371ee" strokeWidth=".85" opacity=".3">
          {Array.from({ length: 36 }, (_, i) => (
            <path
              key={i}
              d={`M-20 ${230 + 3 * i} C220 ${80 + 6 * i} 340 ${785 - 7 * i} 520 ${401 - i * 3} S691 ${284 + i * 3.2} 840 ${125 + i * 9}`}
            />
          ))}
        </g>
      </svg>
      <span className={styles.step}>
        <Play size={17} fill="currentColor" />
        开始任务
      </span>
      <span className={styles.step}>
        <MessageSquareText size={20} />
        确认决策
      </span>
      <span className={styles.step}>
        <Check size={19} strokeWidth={3} />
        验收交付
      </span>
    </div>
  );
}
