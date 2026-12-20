import type { Attachment } from 'svelte/attachments';

/**
 * Makes a <details> dropdown close like a menu: on Escape (focus returns to
 * its summary), on a click outside it, and when focus moves out of it.
 */
export const dismissible: Attachment<HTMLDetailsElement> = (details) => {
  const close = () => (details.open = false);
  const onKeydown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || !details.open) return;
    event.preventDefault();
    close();
    details.querySelector('summary')?.focus();
  };
  const onFocusout = (event: FocusEvent) => {
    if (event.relatedTarget instanceof Node && !details.contains(event.relatedTarget)) close();
  };
  const onPointerdown = (event: PointerEvent) => {
    if (details.open && event.target instanceof Node && !details.contains(event.target)) close();
  };
  details.addEventListener('keydown', onKeydown);
  details.addEventListener('focusout', onFocusout);
  document.addEventListener('pointerdown', onPointerdown);
  return () => {
    details.removeEventListener('keydown', onKeydown);
    details.removeEventListener('focusout', onFocusout);
    document.removeEventListener('pointerdown', onPointerdown);
  };
};
