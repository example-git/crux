import { createEffect, createSignal, onCleanup } from 'solid-js';
import { marked } from 'marked';
import DOMPurify from 'dompurify';

const inlineImage = /^data:image\//i;

function remoteImageLabel(source: string, alt: string) {
  let host = source;
  try { host = new URL(source, location.href).host || source; } catch {}
  return `Load remote image${alt ? ` "${alt}"` : ''} from ${host}`;
}

export function Markdown(props: { text: string; streaming?: boolean; class?: string }) {
  const [html, setHTML] = createSignal('');
  const loaded = new Set<string>();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let latest = '';
  const render = () => {
    timer = undefined;
    const template = document.createElement('template');
    template.innerHTML = DOMPurify.sanitize(marked.parse(latest, { async: false, breaks: true, gfm: true }), { FORBID_TAGS: ['style', 'form', 'input', 'button', 'iframe', 'video', 'audio', 'source', 'picture', 'track'], FORBID_ATTR: ['style', 'srcset', 'poster', 'background'] });
    for (const image of [...template.content.querySelectorAll('img')]) {
      const source = image.getAttribute('src') ?? '';
      if (inlineImage.test(source) || loaded.has(source)) continue;
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'remote-image';
      button.dataset.remoteImage = source;
      if (image.alt) button.dataset.alt = image.alt;
      button.textContent = remoteImageLabel(source, image.alt);
      image.replaceWith(button);
    }
    for (const pre of template.content.querySelectorAll('pre')) {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'copy-code';
      button.dataset.copyCode = 'true';
      button.textContent = 'Copy';
      pre.prepend(button);
    }
    const box = document.createElement('div');
    box.append(template.content);
    setHTML(box.innerHTML);
  };
  createEffect(() => {
    latest = props.text;
    if (!props.streaming) { clearTimeout(timer); render(); }
    else if (!timer) timer = setTimeout(render, 80);
  });
  onCleanup(() => clearTimeout(timer));
  return <div class={`markdown ${props.class ?? ''}`} innerHTML={html()} onClick={event => {
    const target = event.target as HTMLElement;
    const remote = target.closest<HTMLButtonElement>('button[data-remote-image]');
    if (remote) {
      event.preventDefault();
      const source = remote.dataset.remoteImage ?? '';
      loaded.add(source);
      const image = document.createElement('img');
      image.src = source;
      image.alt = remote.dataset.alt ?? '';
      image.loading = 'lazy';
      image.referrerPolicy = 'no-referrer';
      remote.replaceWith(image);
      return;
    }
    const button = target.closest<HTMLButtonElement>('button[data-copy-code]');
    if (button) {
      const code = button.parentElement?.querySelector('code')?.textContent ?? '';
      void navigator.clipboard.writeText(code).then(() => { button.textContent = 'Copied'; setTimeout(() => { button.textContent = 'Copy'; }, 1500); }).catch(() => { button.textContent = 'Copy failed'; });
    }
    const anchor = target.closest('a');
    if (anchor) { anchor.target = '_blank'; anchor.rel = 'noopener noreferrer'; }
  }} />;
}
