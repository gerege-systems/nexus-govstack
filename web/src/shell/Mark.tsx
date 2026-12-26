/** Mark is the platform's sign: an N on a map pin. The name stands beside it, so it is decorative. */
export function Mark({ className = 'size-9 text-lg', light = false }: { className?: string; light?: boolean }) {
  return (
    <span
      aria-hidden
      className={`look-mark grid shrink-0 place-items-center rounded-card font-head font-extrabold ${light ? 'bg-white text-brand' : 'bg-brand text-white'} ${className}`}
    >
      N
    </span>
  );
}
