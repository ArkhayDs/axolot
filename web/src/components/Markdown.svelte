<script lang="ts">
  import { renderMarkdown } from '../lib/markdown';

  // A model answer formatted as markdown; renderMarkdown strips scripts and remote loads.
  let { text }: { text: string } = $props();
  let html = $state('');
  let readyAt = 0;

  /**
   * Render now, then hold the next render back by 4x this one's cost
   * @param {string} source - answer text at this point of the stream
   */
  function render(source: string): void {
    const start = performance.now();
    html = renderMarkdown(source);
    readyAt = performance.now() + 4 * (performance.now() - start);
  }

  // Each streamed token re-renders the whole answer: spacing renders by their cost keeps a long one from freezing the page.
  $effect(() => {
    const source = text;
    const wait = readyAt - performance.now();
    if (wait <= 0) {
      render(source);
      return;
    }
    const timer = setTimeout(() => render(source), wait);
    return () => clearTimeout(timer);
  });
</script>

<!-- shortcut: every render rebuilds the whole HTML, so a link click or a sideways scroll can be lost until the answer ends; diff the DOM if users hit it. -->
<div class="markdown">{@html html}</div>

<style>
  /* :global reaches the injected HTML, .markdown keeps it inside this component. */
  .markdown {
    min-width: 0;
    overflow-wrap: anywhere;
    white-space: normal;
  }

  .markdown > :global(*) {
    margin: 0;
  }

  .markdown > :global(* + *) {
    margin-top: var(--s3);
  }

  .markdown :global(:is(h1, h2, h3, h4, h5, h6)) {
    font-size: var(--text-md);
    font-weight: 600;
    line-height: 1.3;
  }

  .markdown :global(:is(h1, h2)) {
    font-size: var(--text-lg);
  }

  .markdown :global(:is(ul, ol)) {
    padding-left: var(--s5);
  }

  .markdown :global(li + li) {
    margin-top: var(--s1);
  }

  .markdown :global(a) {
    color: var(--accent);
  }

  .markdown :global(code) {
    font-family: var(--mono);
  }

  .markdown :global(:not(pre) > code) {
    padding: 0 var(--s1);
    font-size: 0.9em;
    border-radius: var(--radius-sm);
    background: var(--raised);
  }

  .markdown :global(pre) {
    overflow-x: auto;
    padding: var(--s3);
    border-radius: var(--radius-sm);
    background: var(--ground);
    overflow-wrap: normal;
  }

  /* An .output box is already --ground: code blocks need another surface to stand out. */
  :global(.output) .markdown :global(pre) {
    background: var(--panel);
  }

  .markdown :global(:is(.hljs-keyword, .hljs-selector-tag)) {
    color: var(--code-keyword);
  }

  .markdown :global(:is(.hljs-string, .hljs-regexp)) {
    color: var(--code-string);
  }

  .markdown :global(:is(.hljs-number, .hljs-literal)) {
    color: var(--code-number);
  }

  .markdown :global(.hljs-title) {
    color: var(--code-title);
  }

  .markdown :global(:is(.hljs-type, .hljs-built_in, .hljs-attr)) {
    color: var(--code-type);
  }

  .markdown :global(:is(.hljs-comment, .hljs-meta)) {
    color: var(--code-comment);
  }

  .markdown :global(blockquote) {
    padding-left: var(--s3);
    border-left: 2px solid var(--hairline);
    color: var(--ink-2);
  }

  .markdown :global(hr) {
    border: 0;
    border-top: 1px solid var(--hairline);
  }

  /* Block display lets a wide table scroll instead of stretching the card. */
  .markdown :global(table) {
    display: block;
    max-width: 100%;
    overflow-x: auto;
    border-collapse: collapse;
    font-variant-numeric: tabular-nums;
  }

  .markdown :global(:is(th, td)) {
    padding: var(--s1) var(--s3);
    border: 1px solid var(--hairline);
    text-align: left;
  }

  .markdown :global(th) {
    font-weight: 600;
    background: var(--raised);
  }

  .markdown :global(img) {
    max-width: 100%;
  }
</style>
