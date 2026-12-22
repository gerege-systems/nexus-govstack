import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Composer } from './Composer';
import { renderWith } from '../test/render';

const picture = () => new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], 'cat.png', { type: 'image/png' });

describe('Composer', () => {
  it('sends the picked files with the question and clears them', async () => {
    const onSend = vi.fn();
    const { container } = renderWith(<Composer attach label="Илгээх" onSend={onSend} />);
    const input = container.querySelector('input[type=file]') as HTMLInputElement;
    await userEvent.upload(input, [picture(), new File(['# Plan'], 'plan.md', { type: '' })]);
    expect(await screen.findByText('cat.png')).toBeInTheDocument();
    expect(screen.getByText('plan.md')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Илгээх' }));
    expect(onSend).toHaveBeenCalledWith('', [
      { name: 'cat.png', mime: 'image/png', data: 'iVBORw==', size: 4 },
      { name: 'plan.md', mime: '', data: btoa('# Plan'), size: 6 },
    ]);
    await waitFor(() => expect(screen.queryByText('cat.png')).toBeNull());
  });

  it('refuses a file it cannot carry, and lets one be removed', async () => {
    const { container } = renderWith(<Composer attach label="Илгээх" onSend={vi.fn()} />);
    const input = container.querySelector('input[type=file]') as HTMLInputElement;
    await userEvent.upload(input, new File(['MZ'], 'run.exe', { type: 'application/octet-stream' }), { applyAccept: false });
    expect(await screen.findByRole('alert')).toHaveTextContent('run.exe');
    await userEvent.upload(input, picture());
    await userEvent.click(await screen.findByRole('button', { name: 'cat.png-г хасах' }));
    expect(screen.queryByText('cat.png')).toBeNull();
  });

  it('writes in a saved prompt chosen by "/" and its name', async () => {
    const onSend = vi.fn();
    const prompts = [
      { id: 'p1', name: 'Тайлан', body: '7 хоногийн тайланг товчил', updated_at: '' },
      { id: 'p2', name: 'Орчуулга', body: 'Англи руу орчуул', updated_at: '' },
    ];
    renderWith(<Composer label="Илгээх" onSend={onSend} prompts={prompts} />);
    const box = screen.getByRole('textbox');
    await userEvent.type(box, '/орч');
    const list = screen.getByRole('listbox');
    expect(within(list).getAllByRole('option')).toHaveLength(1);
    await userEvent.keyboard('{Enter}');
    expect(box).toHaveValue('Англи руу орчуул');
    expect(onSend).not.toHaveBeenCalled();
    expect(screen.queryByRole('listbox')).toBeNull();
    await userEvent.keyboard('{Enter}');
    expect(onSend).toHaveBeenCalledWith('Англи руу орчуул', []);

    await userEvent.type(box, '/');
    expect(within(screen.getByRole('listbox')).getAllByRole('option')).toHaveLength(2);
    await userEvent.keyboard('{Escape}');
    expect(screen.queryByRole('listbox')).toBeNull();
  });
});
