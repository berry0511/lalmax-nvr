import { cleanup, fireEvent, render } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { listRecordingPlans, createRecordingPlan } from '$lib/api';
import RecordingPlans from '../routes/RecordingPlans.svelte';

vi.mock('$lib/api', () => ({
  listRecordingPlans: vi.fn(async () => []),
  listStreams: vi.fn(async () => ({ streams: [
    { stream_id: 'existing-stream', name: 'Lobby' },
    { stream_id: 'linked-stream', camera_id: 'device:channel', camera_name: 'Old name' },
  ] })),
  listCameras: vi.fn(async () => []),
  createRecordingPlan: vi.fn(),
  updateRecordingPlan: vi.fn(),
  deleteRecordingPlan: vi.fn(),
}));
vi.mock('$lib/gb-channel-names', async (importOriginal) => ({
  ...await importOriginal<typeof import('$lib/gb-channel-names')>(),
  loadGBChannelNames: vi.fn(async () => new Map([['device:channel', '淮海路沿河桥西-长']])),
}));

afterEach(cleanup);

it('opens a blank form on click and still offers existing streams', async () => {
  const view = render(RecordingPlans);
  await fireEvent.click(view.getByRole('button', { name: /^(新建计划|New plan)$/i }));
  const stream = await view.findByLabelText(/^(流 ID|Stream ID)$/i) as HTMLInputElement;
  const name = view.container.querySelector<HTMLInputElement>('#plan-name')!;
  expect(stream.value).toBe('');
  expect(name.value).toBe('');
  expect(stream.hasAttribute('placeholder')).toBe(false);
  expect(name.hasAttribute('placeholder')).toBe(false);
  expect(view.container.querySelector('datalist option')?.getAttribute('value')).toBe('existing-stream');
});

it('keeps the stream ID when opened from a specific stream', async () => {
  const view = render(RecordingPlans, { initialStreamId: 'linked-stream' });
  const stream = await view.findByLabelText(/^(流 ID|Stream ID)$/i) as HTMLInputElement;
  expect(stream.value).toBe('linked-stream');
  expect(view.container.querySelector<HTMLInputElement>('#plan-name')!.value).toBe('淮海路沿河桥西-长');
});

it('tracks the channel without appending IDs, and protects a typed name on stream changes', async () => {
  const view = render(RecordingPlans);
  await fireEvent.click(view.getByRole('button', { name: /^(新建计划|New plan)$/i }));
  const stream = await view.findByLabelText(/^(流 ID|Stream ID)$/i);
  const name = view.container.querySelector<HTMLInputElement>('#plan-name')!;
  const select = (value: string) => fireEvent.input(stream, { target: { value } });
  await select('existing-stream');
  expect(name.value).toBe('Lobby');
  await select('linked-stream');
  expect(name.value).toBe('淮海路沿河桥西-长');
  await select('unlisted');
  expect(name.value).toBe('');
  await fireEvent.input(name, { target: { value: '夜间录像' } });
  await select('existing-stream');
  expect(name.value).toBe('夜间录像');
  await fireEvent.input(name, { target: { value: '' } });
  await select('linked-stream');
  expect(name.value).toBe('淮海路沿河桥西-长');
});

it('saves the channel name without the stream ID suffix', async () => {
  const view = render(RecordingPlans, { initialStreamId: 'linked-stream' });
  await fireEvent.click(await view.findByRole('button', { name: /^(保存|Save)$/i }));
  expect(createRecordingPlan).toHaveBeenCalledWith(expect.objectContaining({
    stream_id: 'linked-stream', name: '淮海路沿河桥西-长',
  }));
});

it('keeps the saved name when editing a plan for the same stream', async () => {
  vi.mocked(listRecordingPlans).mockResolvedValueOnce([{
    id: 'plan', stream_id: 'linked-stream', name: '人工计划名', mode: 'continuous', enabled: true,
  }]);
  const view = render(RecordingPlans, { initialStreamId: 'linked-stream' });
  const name = await view.findByLabelText(/^(名称|Name|计划名称|Plan name)$/i) as HTMLInputElement;
  expect(name.value).toBe('人工计划名');
});
