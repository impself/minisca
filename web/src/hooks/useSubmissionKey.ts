import { useRef } from 'react';

// 续审幂等键与提交内容绑定：内容不变的重试（网络失败后重发、双击）
// 复用原键取回原运行；每次成功的提交后清空签名，之后即使同文字再发送
// 也换新键，按新的明确提交执行（换技能、失败后重发同理）。
export function useSubmissionKey() {
  const followUpIdemKey = useRef(crypto.randomUUID());
  const followUpSignature = useRef<string | null>(null);
  return { followUpIdemKey, followUpSignature };
}
