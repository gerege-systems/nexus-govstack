import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Markdown } from './Markdown';

afterEach(() => vi.restoreAllMocks());

describe('Markdown', () => {
  it('colours a code block, names its language and copies it', async () => {
    const write = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: write }, configurable: true });
    const { container } = render(<Markdown text={'```go\nfunc main() {}\n```'} />);
    expect(screen.getByText('go')).toBeInTheDocument();
    expect(container.querySelector('.hljs-keyword')).toHaveTextContent('func');
    await userEvent.click(screen.getByRole('button', { name: 'Хуулах' }));
    expect(write).toHaveBeenCalledWith('func main() {}');
  });

  it('typesets mathematics', async () => {
    const { container } = render(<Markdown text={'$$E = mc^2$$'} />);
    await vi.waitFor(() => expect(container.querySelector('.katex')).not.toBeNull());
  });

  it('never runs HTML an answer quotes', () => {
    const { container } = render(<Markdown text={'<img src=x onerror="alert(1)"> <script>alert(1)</script>'} />);
    expect(container.querySelector('img, script')).toBeNull();
  });

  it('shows a diagram that cannot be drawn as its code', async () => {
    render(<Markdown text={'```mermaid\ngraph TD; A-->\n```'} />);
    expect(await screen.findByText(/graph TD/)).toBeInTheDocument();
  });
});

describe('Preview', () => {
  it('runs HTML in the sandboxed artifact frame, posting it once the frame is ready', async () => {
    const { container } = render(<Markdown text={'```html\n<h1>Сайн</h1>\n```'} />);
    await userEvent.click(screen.getByRole('button', { name: 'Урьдчилан харах' }));
    const frame = container.querySelector('iframe') as HTMLIFrameElement;
    expect(frame).toHaveAttribute('src', '/artifact');
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts');
    const post = vi.spyOn(frame.contentWindow as Window, 'postMessage');
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'ready' }, source: frame.contentWindow }));
    expect(post).toHaveBeenCalledWith({ html: '<h1>Сайн</h1>' }, '*');
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'ready' }, source: window }));
    expect(post).toHaveBeenCalledTimes(1);
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'height', height: 5000 }, source: frame.contentWindow }));
    await waitFor(() => expect(frame.style.height).toBe('800px'));
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'height', height: 120 }, source: window }));
    expect(frame.style.height).toBe('800px');
  });

  it('closes a frame that navigates before it is handed the page', async () => {
    const { container } = render(<Markdown text={'```html\n<p>x</p>\n```'} />);
    await userEvent.click(screen.getByRole('button', { name: 'Урьдчилан харах' }));
    const frame = container.querySelector('iframe') as HTMLIFrameElement;
    fireEvent.load(frame);
    fireEvent.load(frame);
    expect(await screen.findByRole('alert')).toBeInTheDocument();
  });

  it('hands the page over once and closes the frame when it navigates away', async () => {
    const { container } = render(<Markdown text={'```html\n<p>x</p>\n```'} />);
    await userEvent.click(screen.getByRole('button', { name: 'Урьдчилан харах' }));
    const frame = container.querySelector('iframe') as HTMLIFrameElement;
    const post = vi.spyOn(frame.contentWindow as Window, 'postMessage');
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'ready' }, source: frame.contentWindow }));
    window.dispatchEvent(new MessageEvent('message', { data: { artifact: 'ready' }, source: frame.contentWindow }));
    expect(post).toHaveBeenCalledTimes(1);
    // The loader, then the answer written into it.
    fireEvent.load(frame);
    fireEvent.load(frame);
    expect(container.querySelector('iframe')).not.toBeNull();
    fireEvent.load(frame);
    expect(await screen.findByRole('alert')).toHaveTextContent('өөр хаяг руу');
    expect(container.querySelector('iframe')).toBeNull();
  });
});
