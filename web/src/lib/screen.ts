/** wide is a screen with room for a list and what is chosen in it side by side (Tailwind's md). */
export const wide = () => !!window.matchMedia?.('(min-width: 768px)').matches;
