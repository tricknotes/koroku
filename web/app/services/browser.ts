import Service from '@ember/service';
import { PasskeyError } from 'koroku-console/utils/errors';
import type {
  PasskeyAssertion,
  PasskeyCreationOptions,
  PasskeyRegistration,
  PasskeyRequestOptions,
} from 'koroku-console/utils/types';

/**
 * Carries "a login just finished" between the console's windows. The login
 * window cannot reach the page that opened it through `window.opener`: the
 * console sends `Cross-Origin-Opener-Policy: same-origin`, so the trip
 * through GitHub cuts the link (ARCHITECTURE 10.3).
 */
const LOGIN_CHANNEL = 'koroku-login';

function toBase64Url(buffer: ArrayBuffer): string {
  let binary = '';
  for (const byte of new Uint8Array(buffer)) {
    binary += String.fromCharCode(byte);
  }
  return btoa(binary)
    .replaceAll('+', '-')
    .replaceAll('/', '_')
    .replaceAll('=', '');
}

function fromBase64Url(text: string): Uint8Array<ArrayBuffer> {
  const binary = atob(text.replaceAll('-', '+').replaceAll('_', '/'));
  return Uint8Array.from(binary, (char) => char.charCodeAt(0));
}

function credentials(ids: string[]): PublicKeyCredentialDescriptor[] {
  return ids.map((id) => ({ type: 'public-key', id: fromBase64Url(id) }));
}

/**
 * Runs a passkey dialog of the browser. The names are those of
 * https://www.w3.org/TR/webauthn-3/#sctn-create-request-exceptions and
 * #sctn-get-request-exceptions.
 */
async function askForPasskey(
  ask: () => Promise<Credential | null>,
): Promise<PublicKeyCredential> {
  if (!('PublicKeyCredential' in window)) throw new PasskeyError('unsupported');
  try {
    const credential = await ask();
    if (credential) return credential as PublicKeyCredential;
  } catch (error) {
    const name = error instanceof Error ? error.name : '';
    if (name === 'NotAllowedError' || name === 'AbortError') {
      throw new PasskeyError('cancelled');
    }
    if (name === 'InvalidStateError') throw new PasskeyError('registered');
    if (name === 'NotSupportedError') throw new PasskeyError('unsupported');
  }
  throw new PasskeyError('failed');
}

/**
 * Things only the browser can do for the page: navigation that leaves the
 * SPA (downloads, full reloads, the login window), messages between the
 * console's windows, passkeys and the clipboard. Kept behind a service so
 * tests can observe them instead of leaving the test page.
 */
export default class BrowserService extends Service {
  /** Query string of the page as it was loaded (`?login_error=...`). */
  get search(): string {
    return window.location.search;
  }

  /** The page is not on screen: a background tab or a minimised window. */
  get hidden(): boolean {
    return document.hidden;
  }

  /** Calls `handler` whenever the page comes back on screen; returns how to stop. */
  onShown(handler: () => void): () => void {
    const listener = () => {
      if (!document.hidden) handler();
    };
    document.addEventListener('visibilitychange', listener);
    return () => document.removeEventListener('visibilitychange', listener);
  }

  assign(url: string): void {
    window.location.assign(url);
  }

  reload(): void {
    window.location.reload();
  }

  /** Opens `url` in a small window of its own; false when it was refused. */
  openWindow(url: string): boolean {
    return (
      window.open(url, 'koroku-login', 'popup,width=520,height=720') !== null
    );
  }

  /** Closes this window; browsers allow it only for a window a script opened. */
  closeWindow(): void {
    window.close();
  }

  /** Tells the console's other windows that a login finished. */
  announceLogin(): void {
    const channel = new BroadcastChannel(LOGIN_CHANNEL);
    channel.postMessage('login');
    channel.close();
  }

  /** Calls `handler` when another window announces a login; returns how to stop. */
  onLogin(handler: () => void): () => void {
    const channel = new BroadcastChannel(LOGIN_CHANNEL);
    channel.onmessage = () => handler();
    return () => channel.close();
  }

  /** Has the user create a passkey; rejects with a `PasskeyError`. */
  async createPasskey(
    options: PasskeyCreationOptions,
  ): Promise<PasskeyRegistration> {
    const credential = await askForPasskey(() =>
      navigator.credentials.create({
        publicKey: {
          challenge: fromBase64Url(options.challenge),
          rp: { id: options.rp_id, name: 'koroku' },
          user: {
            id: fromBase64Url(options.user_handle),
            name: options.user_name,
            displayName: options.user_name,
          },
          pubKeyCredParams: options.algorithms.map((alg) => ({
            type: 'public-key',
            alg,
          })),
          excludeCredentials: credentials(options.exclude_credential_ids),
          authenticatorSelection: {
            residentKey: 'preferred',
            userVerification: 'required',
          },
          attestation: 'none',
          timeout: options.timeout_ms,
        },
      }),
    );
    const response = credential.response as AuthenticatorAttestationResponse;
    const publicKey = response.getPublicKey?.();
    if (!publicKey) throw new PasskeyError('unsupported');
    return {
      client_data_json: toBase64Url(response.clientDataJSON),
      authenticator_data: toBase64Url(response.getAuthenticatorData()),
      public_key: toBase64Url(publicKey),
      algorithm: response.getPublicKeyAlgorithm(),
    };
  }

  /**
   * Has the user confirm with one of the passkeys; rejects with a
   * `PasskeyError`. Aborting `signal` closes the browser's dialog.
   */
  async usePasskey(
    options: PasskeyRequestOptions,
    signal: AbortSignal,
  ): Promise<PasskeyAssertion> {
    const credential = await askForPasskey(() =>
      navigator.credentials.get({
        signal,
        publicKey: {
          challenge: fromBase64Url(options.challenge),
          rpId: options.rp_id,
          allowCredentials: credentials(options.credential_ids),
          userVerification: 'required',
          timeout: options.timeout_ms,
        },
      }),
    );
    const response = credential.response as AuthenticatorAssertionResponse;
    return {
      credential_id: toBase64Url(credential.rawId),
      client_data_json: toBase64Url(response.clientDataJSON),
      authenticator_data: toBase64Url(response.authenticatorData),
      signature: toBase64Url(response.signature),
    };
  }

  /** Puts text on the clipboard; rejects when the browser refuses. */
  async copy(text: string): Promise<void> {
    await navigator.clipboard.writeText(text);
  }
}

declare module '@ember/service' {
  interface Registry {
    browser: BrowserService;
  }
}
