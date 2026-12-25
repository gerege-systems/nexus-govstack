import { useEffect, useId, useRef, useState } from 'react';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import rehypeHighlight from 'rehype-highlight';
import type { ReactNode } from 'react';
import type { Options } from 'react-markdown';
import { useT } from '../lib/i18n';
import { dark } from '../lib/theme';

/** math is KaTeX's two plugins, loaded the first time an answer has a $. */
type Plugins = NonNullable<Options['remarkPlugins']>;
let math: { remark: Plugins; rehype: Plugins } | null = null;
async function loadMath() {
  if (math) return math;
  const [{ default: remarkMath }, { default: rehypeKatex }] = await Promise.all([
    import('remark-math'),
    import('rehype-katex'),
    import('katex/dist/katex.min.css'),
  ]);
  math = { remark: [remarkMath], rehype: [rehypeKatex] };
  return math;
}

/**
 * Markdown renders an answer. Raw HTML in it is shown as text, never parsed:
 * an answer can quote anything a tool found, and none of it may run here.
 * Code is coloured and can be copied, ```mermaid draws a diagram (mermaid's
 * strict mode, which sanitises its SVG), and $…$ / $$…$$ is typeset by KaTeX
 * with its trust off.
 */
export function Markdown({ text }: { text: string }) {
  const wants = text.includes('$');
  const [loaded, setLoaded] = useState(math);
  useEffect(() => {
    if (wants && !loaded) void loadMath().then(setLoaded);
  }, [wants, loaded]);
  const maths = wants ? loaded : null;
  return (
    <div className="prose-chat break-words">
      <ReactMarkdown
        remarkPlugins={[remarkGfm, ...(maths?.remark ?? [])]}
        rehypePlugins={[...(maths?.rehype ?? []), [rehypeHighlight, { detect: false }]]}
        skipHtml
        components={{
          a: ({ href, children }) => (
            <a href={href} target="_blank" rel="noopener noreferrer nofollow">
              {children}
            </a>
          ),
          pre: ({ children }) => <Code>{children}</Code>,
        }}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
}

/** language is a fenced block's language, from the class react-markdown gives its <code>. */
function language(node: ReactNode): string {
  const props = (node as { props?: { className?: string } } | null)?.props;
  return /language-([\w-]+)/.exec(props?.className ?? '')?.[1] ?? '';
}

/** source is the text of a code element's children, however highlighting split it. */
function source(node: ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(source).join('');
  const props = (node as { props?: { children?: ReactNode } } | null)?.props;
  return props ? source(props.children) : '';
}

function Code({ children }: { children: ReactNode }) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  const [preview, setPreview] = useState(false);
  const lang = language(children);
  const text = source(children).replace(/\n$/, '');
  if (lang === 'mermaid') return <Diagram code={text} />;
  const previewable = lang === 'html' || lang === 'svg';
  return (
    <div className="my-3 overflow-hidden rounded-xl border border-line bg-muted">
      <div className="flex items-center justify-between gap-2 px-3 py-1.5 text-xs text-ink-subtle">
        <span className="flex-1">{lang || 'text'}</span>
        {previewable && (
          <button type="button" aria-pressed={preview} className="rounded px-1.5 py-0.5 hover:bg-line hover:text-ink" onClick={() => setPreview((p) => !p)}>
            {preview ? t('chat.code') : t('chat.preview')}
          </button>
        )}
        <button
          type="button"
          className="rounded px-1.5 py-0.5 hover:bg-line hover:text-ink"
          onClick={() => {
            void navigator.clipboard?.writeText(text);
            setCopied(true);
            setTimeout(() => setCopied(false), 1500);
          }}
        >
          {copied ? t('chat.copied') : t('chat.copy')}
        </button>
      </div>
      {preview ? (
        <Preview html={lang === 'svg' ? `<body style="margin:0">${text}</body>` : text} />
      ) : (
        <pre className="!m-0 !rounded-none !bg-transparent">{children}</pre>
      )}
    </div>
  );
}

/**
 * Preview runs an answer's HTML in the artifact frame (/artifact): sandboxed
 * to an opaque origin, under a policy that lets no request out. The document
 * is posted once the frame says it is ready, never put in its address.
 */
export function Preview({ html, title }: { html: string; title?: string }) {
  const t = useT();
  const frame = useRef<HTMLIFrameElement>(null);
  const loads = useRef(0);
  const sent = useRef(false);
  const [height, setHeight] = useState(384);
  const [left, setLeft] = useState(false);
  useEffect(() => {
    sent.current = false;
    const heard = (e: MessageEvent) => {
      if (e.source !== frame.current?.contentWindow || loads.current > 2) return;
      const data = e.data as { artifact?: string; height?: unknown } | null;
      // The page is handed over once, to the loader that asked first.
      if (data?.artifact === 'ready' && !sent.current) {
        sent.current = true;
        frame.current?.contentWindow?.postMessage({ html }, '*');
      }
      // The frame's word on its height is bounded: it is the frame's own page.
      if (data?.artifact === 'height' && typeof data.height === 'number') setHeight(Math.min(Math.max(Math.ceil(data.height), 64), 800));
    };
    window.addEventListener('message', heard);
    return () => window.removeEventListener('message', heard);
  }, [html]);
  if (left) {
    return (
      <p role="alert" className="rounded-xl border border-highlight bg-warn-soft px-3 py-2 text-sm">
        {t('chat.previewLeft')}
      </p>
    );
  }
  // The frame loads twice by design: the loader, then the answer written
  // into it (document.close ends in a load). Any other load is the content
  // navigating somewhere else (a link, a refresh, location=), which CSP
  // cannot stop; closing the frame does.
  const loaded = () => {
    loads.current += 1;
    if (loads.current > (sent.current ? 2 : 1)) setLeft(true);
  };
  return (
    <iframe
      ref={frame}
      title={title ?? t('chat.preview')}
      src="/artifact"
      sandbox="allow-scripts"
      onLoad={loaded}
      style={{ height }}
      className="w-full border-0 bg-white"
    />
  );
}

/**
 * Diagram draws a mermaid block. mermaid is loaded only when an answer has
 * one; a block that does not parse — one still being written, say — is shown
 * as its code.
 */
function Diagram({ code }: { code: string }) {
  const id = useId().replace(/[^a-zA-Z0-9]/g, '');
  const [svg, setSvg] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    void (async () => {
      try {
        const { default: mermaid } = await import('mermaid');
        mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: dark() ? 'dark' : 'default' });
        const out = await mermaid.render(`m${id}`, code);
        if (live) setSvg(out.svg);
      } catch {
        if (live) setSvg(null);
      }
    })();
    return () => {
      live = false;
    };
  }, [code, id]);
  if (!svg) {
    return (
      <pre>
        <code>{code}</code>
      </pre>
    );
  }
  // mermaid's strict security level runs its SVG through DOMPurify.
  return (
    <div role="img" aria-label="mermaid" className="my-3 overflow-x-auto rounded-xl border border-line bg-card p-3" dangerouslySetInnerHTML={{ __html: svg }} />
  );
}
