import { createEffect, createSignal, on, onCleanup, onMount, Show } from 'solid-js';
import { Markdown } from './markdown.tsx';
import type { CruxState } from './state.ts';
import { errorText, Modal, Row, Switch } from './ui.tsx';

type Update = { check: boolean; auto: boolean; tag: string; notes: string; staged: boolean; message: string };
type Action = 'startup' | 'status' | 'preferences' | 'check' | 'install' | 'ignore';

export function createUpdates(client: CruxState) {
  const [prefs, setPrefs] = createSignal<Update>();
  const [release, setRelease] = createSignal<Update>();
  const [busy, setBusy] = createSignal<Action>();
  const [error, setError] = createSignal('');
  const [manual, setManual] = createSignal(false);
  const controller = new AbortController();
  onCleanup(() => controller.abort());
  let revision = 0;
  async function run(action: Action, fields: Partial<Update> = {}) {
    const background = action === 'startup' || action === 'status';
    if (!background && busy()) return;
    if (!background) { setBusy(action); setError(''); revision++; }
    const generation = revision;
    try {
      const result = await client.api.request<Update>('/ui/settings/updates', 'POST', { action, ...fields }, controller.signal);
      if (controller.signal.aborted) return;
      if (action === 'startup') {
        if (result.tag && !manual() && (generation === revision || prefs()?.check && (!result.staged || prefs()?.auto))) setRelease(result);
        return;
      }
      if (generation !== revision) return;
      setPrefs(result);
      if (action === 'preferences') {
        if (!result.check || !result.auto && release()?.staged) setRelease(undefined);
      } else if (action === 'ignore') {
        setRelease(undefined);
        client.toast(`Skipping Crux ${fields.tag} until the next release`, 'success');
      } else if (action === 'check' || action === 'install') {
        setManual(true);
        setRelease(result.tag ? result : undefined);
        if (!result.tag) client.toast(result.message, 'success');
      }
    } catch (reason) {
      if (!controller.signal.aborted && generation === revision) setError(errorText(reason));
    } finally { if (!background) setBusy(undefined); }
  }
  createEffect(on(() => client.state.startup?.native_updates, enabled => {
    if (enabled) { void run('status'); void run('startup'); }
  }));
  return { prefs, release, busy, error, manual, run, close() { if (!busy()) { setRelease(undefined); setError(''); setManual(false); } } };
}

export type Updates = ReturnType<typeof createUpdates>;

export function UpdatePreferences(props: { updates: Updates }) {
  const u = props.updates;
  return <>
    <Show when={u.prefs()}>{p => <>
      <Row title="Auto-check for Updates" detail="Check once when the local host starts. Turning this off also disables automatic installation.">
        <Switch label="Auto-check for Updates" disabled={!!u.busy()} checked={p().check} onChange={check => void u.run('preferences', { check, auto: false })} />
      </Row>
      <Row title="Auto-update" detail="Enable startup checks, download and verify releases, and install when the local Crux host exits.">
        <Switch label="Auto-update" disabled={!!u.busy()} checked={p().auto} onChange={auto => void u.run('preferences', { check: auto || p().check, auto })} />
      </Row>
    </>}</Show>
    <Row title="Crux updates" detail="Review the latest stable release, including a previously ignored version.">
      <button disabled={!!u.busy()} onClick={() => void u.run('check')}>{u.busy() === 'check' ? 'Checking…' : 'Check for updates'}</button>
    </Row>
    <Show when={u.error()}><p role="alert" class="form-error">{u.error()}</p></Show>
  </>;
}

export function ReleaseDialog(props: { updates: Updates; version: string }) {
  const u = props.updates;
  let notes!: HTMLDivElement;
  onMount(() => notes.focus());
  return <Show when={u.release()}>{release => <Modal size="large" class="release-notes" title={`Crux ${release().tag}`}
    subtitle={`Current: ${props.version} · ${release().staged ? 'Verified. Installs when the local Crux host exits.' : 'Update available'}`} close={u.close}>
    <div class="modal-body" ref={notes} tabIndex={0} aria-label="Release notes"><Markdown text={release().notes || 'No release notes were published.'} /></div>
    <Show when={u.error()}><p role="alert" class="form-error">{u.error()}</p></Show>
    <footer class="modal-foot">
      <button disabled={!!u.busy()} onClick={u.close}>{release().staged ? 'Close' : 'Not now'}</button>
      <button disabled={!!u.busy()} onClick={() => void u.run('ignore', { tag: release().tag })}>Ignore until next update</button>
      <Show when={!release().staged}><button class="primary" disabled={!!u.busy()} onClick={() => void u.run('install', { tag: release().tag })}>{u.busy() === 'install' ? 'Downloading and verifying…' : 'Install on exit'}</button></Show>
    </footer>
  </Modal>}</Show>;
}
