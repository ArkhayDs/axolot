// Transition timing shared by the animated views.

import { cubicOut } from 'svelte/easing';

// Svelte transitions run in JS, out of reach of the global reduced-motion CSS rule.
export const motion = { duration: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 180, easing: cubicOut };

// Chat messages glide up into place; what follows the question waits for it to land.
export const rise = { ...motion, y: 8 };
export const riseAfter = { ...rise, delay: motion.duration };

/**
 * Rise for an element inserted after the question was sent; waits only for what is left of its landing
 * @param {number} sentAt - performance.now() when the question was sent
 * @returns {object} fly params
 */
export function riseSince(sentAt: number) {
  return { ...rise, delay: Math.max(0, motion.duration - (performance.now() - sentAt)) };
}
