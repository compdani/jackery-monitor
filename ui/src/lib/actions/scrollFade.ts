import type { Attachment } from 'svelte/attachments';

/**
 * Marks which edges of a scroll box still have content beyond them
 * (`data-more="left bottom"`), so CSS can fade just those edges. A clipped row
 * or tab then reads as "scroll for more" instead of a rendering fault.
 */
export const scrollFade: Attachment<HTMLElement> = (node) => {
  const update = () => {
    const more: string[] = [];
    if (node.scrollLeft > 2) more.push('left');
    if (node.scrollLeft + node.clientWidth < node.scrollWidth - 2) more.push('right');
    if (node.scrollTop + node.clientHeight < node.scrollHeight - 2) more.push('bottom');
    node.dataset.more = more.join(' ');
  };
  update();
  node.addEventListener('scroll', update, { passive: true });
  const size = new ResizeObserver(update);
  size.observe(node);
  // Rows arrive after the box is mounted; watch the content's size too.
  for (const child of node.children) size.observe(child);
  const rows = new MutationObserver(update);
  rows.observe(node, { childList: true, subtree: true });
  return () => {
    node.removeEventListener('scroll', update);
    size.disconnect();
    rows.disconnect();
  };
};
