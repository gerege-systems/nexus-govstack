/** Mark is the platform's sign. The name stands beside it, so it is decorative. */
export function Mark({ className = 'size-9' }: { className?: string }) {
  return <img src="/logo.webp" alt="" width={128} height={128} className={`shrink-0 rounded-full ${className}`} />;
}
