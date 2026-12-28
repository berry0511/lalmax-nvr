import { cleanup, fireEvent, render, waitFor, within } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import Dashboard from '../routes/Dashboard.svelte';
import WebRTCPlayer from '../components/WebRTCPlayer.svelte';
import { apiRequest, listStreams } from '$lib/api';
import { getStreamingSettings } from '$lib/api/settings';

vi.mock('$lib/api', async (importOriginal) => ({
  ...await importOriginal<typeof import('$lib/api')>(),
  getDashboardCameras: vi.fn(async () => []),
  listProtocols: vi.fn(async () => []),
  listStreams: vi.fn(),
  subscribeNvrEvents: vi.fn(() => () => {}),
  apiRequest: vi.fn(async (path: string) => path === '/users/me/preferences/dashboard'
    ? { layout: 1, slots: ['stream101'] }
    : {}),
}));
vi.mock('$lib/api/settings', () => ({
  getStreamingSettings: vi.fn(),
}));
vi.mock('$lib/gb-channel-names', async (importOriginal) => ({
  ...await importOriginal<typeof import('$lib/gb-channel-names')>(),
  loadGBChannelNames: vi.fn(async () => new Map()),
}));

afterEach(cleanup);

it.each([
  ['rtsp', 'webrtc', 'WebRTC'],
  ['rtmp', 'flv', 'HTTP-FLV'],
] as const)('shows one title for a %s push played via %s', async (source_type, protocol, playerLabel) => {
  vi.mocked(getStreamingSettings).mockResolvedValue({ default_protocol: protocol } as Awaited<ReturnType<typeof getStreamingSettings>>);
  vi.mocked(listStreams).mockResolvedValue({
    streams: [{ engine: 'lalmax', stream_id: 'stream101', source_type, managed: false, active: true }],
    total: 1, limit: 100, offset: 0,
  });

  const view = render(Dashboard);
  const cell = await view.findByRole('button', { name: 'stream101' });
  await waitFor(() => expect(cell.querySelector('video')).not.toBeNull());
  expect(within(cell).getAllByText('stream101')).toHaveLength(1);
  expect(within(cell).getByText(/^(在线|Online)$/)).toBeTruthy();
  expect(within(cell).queryByText(playerLabel)).toBeNull();
});

it.each([
  ['waiting', /^(待接入|Waiting for input)$/, /^(等待流接入|Waiting for stream input)$/],
  ['offline', /^(离线|Offline)$/, /^(流已离线|Stream is offline)$/],
] as const)('shows the %s status without mounting a player in a saved slot', async (status, badge, message) => {
  vi.mocked(getStreamingSettings).mockResolvedValue({ default_protocol: 'webrtc' } as Awaited<ReturnType<typeof getStreamingSettings>>);
  vi.mocked(listStreams).mockResolvedValue({
    streams: [{ engine: 'lalmax', stream_id: 'stream101', source_type: 'rtmp', managed: false, active: false, status }],
    total: 1, limit: 100, offset: 0,
  });

  const view = render(Dashboard);
  const cell = await view.findByRole('button', { name: 'stream101' });
  expect(within(cell).getByText(badge)).toBeTruthy();
  expect(within(cell).getByText(message)).toBeTruthy();
  expect(cell.querySelector('video')).toBeNull();
});

it('keeps the WebRTC title bar by default for direct player use', () => {
  const view = render(WebRTCPlayer, { cameraId: 'camera-1', cameraName: 'Camera one' });
  expect(view.getByText('Camera one')).toBeTruthy();
  expect(view.getByText('WebRTC')).toBeTruthy();
});

it('expands a stream to one column without leaving empty grid slots, and restores the layout', async () => {
  vi.mocked(getStreamingSettings).mockResolvedValue({ default_protocol: 'webrtc' } as Awaited<ReturnType<typeof getStreamingSettings>>);
  vi.mocked(listStreams).mockResolvedValue({
    streams: [{ engine: 'lalmax', stream_id: 'stream101', source_type: 'rtmp', managed: false, active: false }],
    total: 1, limit: 100, offset: 0,
  });
  const view = render(Dashboard);
  const cell = await view.findByRole('button', { name: 'stream101' });
  for (const size of [4, 6, 9, 16, 1]) {
    await fireEvent.click(view.getByRole('button', { name: String(size) }));
    const grid = cell.parentElement!;
    expect(grid.children).toHaveLength(size);
    await fireEvent.click(cell);
    expect(grid.classList.contains('grid-cols-1')).toBe(true);
    expect(grid.children).toHaveLength(1);
    expect(cell.classList.contains('cell-expanded')).toBe(true);
    await fireEvent.click(cell);
    expect(grid.children).toHaveLength(size);
    expect(cell.classList.contains('cell-expanded')).toBe(false);
  }
});

it('keeps hidden assignments in account preferences and restores them after reloading', async () => {
  const slots = ['stream101', 'stream102', 'stream103', 'stream104'];
  const endpoint = '/users/me/preferences/dashboard';
  let saved = { layout: 4, slots };
  vi.mocked(listStreams).mockResolvedValue({
    streams: slots.map(stream_id => ({ engine: 'lalmax', stream_id, source_type: 'rtmp', managed: false, active: false })),
    total: 4, limit: 100, offset: 0,
  });
  const request = vi.mocked(apiRequest);
  const original = request.getMockImplementation()!;
  request.mockImplementation(async (path, init) => {
    if (path !== endpoint) return original(path, init);
    if (init?.method === 'PUT') saved = JSON.parse(String(init.body));
    return saved as never;
  });
  try {
    const first = render(Dashboard);
    await first.findByRole('button', { name: 'stream104' });
    await fireEvent.click(first.getByRole('button', { name: '1' }));
    expect(first.queryByRole('button', { name: 'stream104' })).toBeNull();
    const fill = first.getByRole('button', { name: /^(填满画面|Fill frame)$/ });
    expect(fill.getAttribute('aria-pressed')).toBe('false');
    await fireEvent.click(fill);
    expect(first.container.querySelector('.monitor-grid.fill-picture')).toBeTruthy();
    await waitFor(() => expect(saved).toEqual({ layout: 1, slots, fit: 'cover' }));

    first.unmount();
    const reloaded = render(Dashboard);
    await reloaded.findByRole('button', { name: 'stream101' });
    expect(reloaded.queryByRole('button', { name: 'stream104' })).toBeNull();
    expect(reloaded.container.querySelector('.monitor-grid.fill-picture')).toBeTruthy();
    await fireEvent.click(reloaded.getByRole('button', { name: '4' }));
    for (const name of slots) expect(reloaded.getByRole('button', { name })).toBeTruthy();
    await waitFor(() => expect(saved.layout).toBe(4));
  } finally {
    request.mockImplementation(original);
  }
});

async function openEditor() {
  vi.mocked(apiRequest).mockClear();
  vi.mocked(getStreamingSettings).mockResolvedValue({ default_protocol: 'webrtc' } as Awaited<ReturnType<typeof getStreamingSettings>>);
  vi.mocked(listStreams).mockResolvedValue({
    streams: ['stream101', 'stream102', 'stream103', 'stream104'].map((stream_id, index) => ({
      stream_id, source_type: index < 2 ? 'rtmp' : 'rtsp', engine: 'lalmax', managed: false, active: index !== 2,
    })),
    total: 4, limit: 100, offset: 0,
  });
  const view = render(Dashboard);
  const first = await view.findByRole('button', { name: 'stream101' });
  await waitFor(() => expect(first.querySelector('video')).not.toBeNull());
  const player = first.querySelector('video');
  const button = (name: string | RegExp) => view.getByRole('button', { name });
  const tile = (index: number) => view.container.querySelectorAll<HTMLButtonElement>('.tile-target')[index];
  const source = (id: string) => within(view.getByRole('complementary')).getByText(id).closest('button')!;
  const writes = () => vi.mocked(apiRequest).mock.calls.filter(([path, init]) =>
    path === '/users/me/preferences/dashboard' && init?.method === 'PUT');
  await fireEvent.click(button(/^(编辑布局|Edit layout)$/));
  return { view, first, player, button, tile, source, writes };
}

it('previews changes without mounting draft streams or saving on Escape', async () => {
  const { view, player, button, tile, source, writes } = await openEditor();
  await fireEvent.click(button('6'));
  expect(view.container.querySelectorAll('.tile-target')).toHaveLength(6);
  await fireEvent.click(button(/^(填满画面|Fill frame)$/));
  await fireEvent.click(source('stream102'));
  expect(tile(0).getAttribute('aria-label')).toContain('stream102');
  expect(tile(1).getAttribute('aria-pressed')).toBe('true');
  expect(view.container.querySelectorAll('video')).toHaveLength(1);
  await fireEvent.keyDown(window, { key: 'z', ctrlKey: true });
  expect(tile(0).getAttribute('aria-label')).toContain('stream101');
  await fireEvent.keyDown(window, { key: 'Escape' });
  expect(view.container.querySelector('.monitor-grid.fill-picture')).toBeNull();
  expect(view.container.querySelector('.monitor-grid')!.children).toHaveLength(1);
  expect(view.container.querySelector('video')).toBe(player);
  expect(writes()).toHaveLength(0);
});

it('filters by protocol, fills only unused online sources, and retains hidden cells on apply', async () => {
  const { view, button, tile, writes } = await openEditor();
  await fireEvent.click(button('4'));
  const search = view.getByRole('searchbox');
  await fireEvent.input(search, { target: { value: 'RTSP' } });
  expect(view.container.querySelectorAll('.source-row')).toHaveLength(2);
  await fireEvent.click(button(/^(填入空格|Fill empty)/));
  expect(tile(0).getAttribute('aria-label')).toContain('stream101');
  expect(tile(1).getAttribute('aria-label')).toContain('stream104');
  expect(tile(2).getAttribute('aria-pressed')).toBe('true');
  await fireEvent.input(search, { target: { value: '' } });
  await fireEvent.click(button(/^(填入空格|Fill empty)/));
  expect(tile(2).getAttribute('aria-label')).toContain('stream102');
  expect(button(/^(填入空格|Fill empty)/).hasAttribute('disabled')).toBe(true);
  await fireEvent.click(button(/^(填满画面|Fill frame)$/));
  await fireEvent.click(button('1'));
  expect(writes()).toHaveLength(0);
  await fireEvent.click(button(/^(应用布局|Apply layout)$/));
  await waitFor(() => expect(writes()).toHaveLength(1));
  expect(JSON.parse(String(writes()[0][1]?.body))).toEqual({
    layout: 1, slots: ['stream101', 'stream104', 'stream102', null], fit: 'cover',
  });
});

it('drags, swaps, clears, undoes and reuses sources without remounting the original video', async () => {
  const { view, player, button, tile, source } = await openEditor();
  await fireEvent.click(button('4'));
  await fireEvent.dragStart(source('stream102'));
  await fireEvent.drop(tile(1));
  await fireEvent.dragStart(tile(0));
  await fireEvent.drop(tile(1));
  expect(tile(0).getAttribute('aria-label')).toContain('stream102');
  expect(tile(1).getAttribute('aria-label')).toContain('stream101');
  await fireEvent.click(view.container.querySelector('.tile-remove')!);
  expect(tile(0).getAttribute('aria-label')).not.toContain('stream102');
  await fireEvent.click(button(/^(撤销|Undo)$/));
  await fireEvent.click(tile(2));
  await fireEvent.click(source('stream101'));
  expect(view.container.querySelectorAll('video')).toHaveLength(1);
  await fireEvent.click(button(/^(应用布局|Apply layout)$/));
  await waitFor(() => expect(view.queryByRole('complementary')).toBeNull());
  expect(view.getAllByRole('button', { name: 'stream101' })).toHaveLength(2);
  expect(view.container.querySelector('.monitor-grid')!.children[1].querySelector('video')).toBe(player);
});
