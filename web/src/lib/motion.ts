// Transition timing shared by the animated views.

import { cubicOut } from 'svelte/easing';

// Svelte transitions run in JS, out of reach of the global reduced-motion CSS rule.
export const motion = { duration: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 180, easing: cubicOut };
