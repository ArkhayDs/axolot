/** Model answers as sanitized HTML: a model can echo markup from an MCP server or an attached document. */
import DOMPurify from 'dompurify';
import hljs from 'highlight.js/lib/core';
import bash from 'highlight.js/lib/languages/bash';
import go from 'highlight.js/lib/languages/go';
import javascript from 'highlight.js/lib/languages/javascript';
import json from 'highlight.js/lib/languages/json';
import python from 'highlight.js/lib/languages/python';
import sql from 'highlight.js/lib/languages/sql';
import typescript from 'highlight.js/lib/languages/typescript';
import { Marked } from 'marked';

// Only what markdown produces: anything else that loads a URL (video, audio, style) never reaches the page.
const ALLOWED_TAGS = ['a', 'blockquote', 'br', 'code', 'del', 'em', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'hr', 'img', 'li', 'ol', 'p', 'pre', 'span', 'strong', 'table', 'tbody', 'td', 'th', 'thead', 'tr', 'ul'];
const ALLOWED_ATTR = ['align', 'alt', 'class', 'href', 'src', 'start', 'title'];

for (const [name, language] of Object.entries({ bash, go, javascript, json, python, sql, typescript })) {
  hljs.registerLanguage(name, language);
}

const marked = new Marked({
  breaks: true,
  renderer: {
    // Unknown or missing language: false falls back to marked's plain block.
    code({ text, lang }) {
      const language = lang?.match(/^\S+/)?.[0] ?? '';
      if (!hljs.getLanguage(language)) return false;
      return `<pre><code class="hljs">${hljs.highlight(text, { language }).value}\n</code></pre>\n`;
    },
  },
});

// A remote image would call its site on display, and its URL can carry what the model read.
DOMPurify.addHook('uponSanitizeElement', (node, data) => {
  if (data.tagName !== 'img') return;
  const img = node as Element;
  const src = img.getAttribute('src') ?? '';
  if (/^data:image\//i.test(src)) return;
  const link = img.ownerDocument.createElement('a');
  link.setAttribute('href', src);
  link.textContent = imageLabel(img.getAttribute('alt') ?? '', src);
  img.replaceWith(link);
});

DOMPurify.addHook('afterSanitizeAttributes', (node) => {
  if (node.nodeName !== 'A' || !(node as Element).hasAttribute('href')) return;
  (node as Element).setAttribute('target', '_blank');
  (node as Element).setAttribute('rel', 'noopener noreferrer');
});

/**
 * Link text standing in for a remote image
 * @param {string} alt - image alt text
 * @param {string} src - image URL
 * @returns {string} - "Image : alt (domain)", parts dropped when missing
 */
function imageLabel(alt: string, src: string): string {
  let host = '';
  try {
    host = new URL(src).hostname;
  } catch {
    // Relative or malformed URL: no domain to show.
  }
  const label = alt ? `Image : ${alt}` : 'Image';
  return host ? `${label} (${host})` : label;
}

/**
 * Whole-text JSON object or array as a fenced json block, so it shows indented and colored
 * @param {string} text - raw model output
 * @returns {string} - markdown code block, or text unchanged when not a JSON object/array
 */
export function jsonAsCode(text: string): string {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return text;
  }
  if (typeof value !== 'object' || value === null) return text;
  const pretty = JSON.stringify(value, null, 2);
  // The fence must outrun any backtick run inside the JSON strings.
  const fence = '`'.repeat(Math.max(3, ...(pretty.match(/`+/g) ?? []).map((run) => run.length + 1)));
  return `${fence}json\n${pretty}\n${fence}`;
}

/**
 * Markdown to sanitized HTML, safe for {@html}
 * @param {string} text - raw model output
 * @returns {string} - HTML without scripts, handlers or remote loads
 */
export function renderMarkdown(text: string): string {
  return DOMPurify.sanitize(marked.parse(text, { async: false }), { ALLOWED_TAGS, ALLOWED_ATTR });
}
