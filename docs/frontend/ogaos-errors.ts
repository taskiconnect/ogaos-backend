// Reference client for the OgaOS error contract (docs/ERROR_HANDLING.md).
// Framework-agnostic: works with React, Next.js, Vue or plain TypeScript.
// Copy it into the web app and connect `notify` to your toast component.

export type ErrorAction =
  | "fix_fields" | "retry" | "sign_in" | "upgrade" | "wait" | "refresh" | "contact_support" | "none";

export interface UserError {
  code: string;
  message: string;
  fields: Record<string, string>;
  action: ErrorAction;
  retryable: boolean;
  requestId?: string;
  status: number; // 0 when no response was received
}

export class ApiError extends Error {
  constructor(public readonly info: UserError) {
    super(info.message);
  }
}

export interface ApiSuccess<T> {
  data: T;
  message?: string; // standard success message for write operations
}

const CLIENT_ERRORS: Record<string, Omit<UserError, "status">> = {
  NETWORK_UNAVAILABLE: {
    code: "NETWORK_UNAVAILABLE",
    message: "Unable to connect. Please check your internet connection and try again.",
    fields: {}, action: "retry", retryable: true,
  },
  TIMEOUT: {
    code: "TIMEOUT",
    message: "This is taking longer than expected. Please try again shortly.",
    fields: {}, action: "retry", retryable: true,
  },
  INTERNAL_ERROR: {
    code: "INTERNAL_ERROR",
    message: "Something went wrong while processing your request. Please try again shortly.",
    fields: {}, action: "retry", retryable: true,
  },
};

/** Converts any thrown value into a UserError. Never surfaces raw text. */
export function toUserError(err: unknown): UserError {
  if (err instanceof ApiError) return err.info;
  if (err instanceof DOMException && err.name === "AbortError") return { ...CLIENT_ERRORS.TIMEOUT, status: 0 };
  if (err instanceof TypeError) return { ...CLIENT_ERRORS.NETWORK_UNAVAILABLE, status: 0 }; // fetch network failure
  return { ...CLIENT_ERRORS.INTERNAL_ERROR, status: 0 };
}

function parseError(status: number, body: any, headers: Headers): UserError {
  const e = body?.error;
  if (e && typeof e.code === "string") {
    return {
      code: e.code,
      message: e.message,
      fields: e.fields ?? {},
      action: e.action ?? "none",
      retryable: !!e.retryable,
      requestId: e.request_id ?? headers.get("X-Request-ID") ?? undefined,
      status,
    };
  }
  // A proxy or CDN answered (for example an HTML 502 page): never show its text.
  return { ...CLIENT_ERRORS.INTERNAL_ERROR, status, requestId: headers.get("X-Request-ID") ?? undefined };
}

const WRITE_METHODS = new Set(["POST", "PUT", "PATCH", "DELETE"]);

export interface RequestOptions {
  /** Generate once per user action (crypto.randomUUID()) and reuse on every retry. */
  idempotencyKey?: string;
  timeoutMs?: number;
  token?: string;
  signal?: AbortSignal;
}

/**
 * Calls the API. For writes, a request that got no response is retried once
 * with the same idempotency key: the server replays the original result instead
 * of recording it twice, so the user is never told "failed" for something that
 * was actually saved.
 */
export async function apiRequest<T>(
  baseUrl: string, method: string, path: string, body?: unknown, opts: RequestOptions = {},
): Promise<ApiSuccess<T>> {
  const isWrite = WRITE_METHODS.has(method.toUpperCase());
  const key = isWrite ? opts.idempotencyKey ?? crypto.randomUUID() : undefined;
  const attempts = isWrite ? 2 : 1;

  let lastErr: unknown;
  for (let attempt = 1; attempt <= attempts; attempt++) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), opts.timeoutMs ?? 20000);
    opts.signal?.addEventListener("abort", () => controller.abort(), { once: true });
    try {
      const headers: Record<string, string> = { Accept: "application/json", "X-Request-ID": crypto.randomUUID() };
      if (body !== undefined) headers["Content-Type"] = "application/json";
      if (key) headers["X-Idempotency-Key"] = key;
      if (opts.token) headers.Authorization = `Bearer ${opts.token}`;

      const res = await fetch(baseUrl + path, {
        method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal: controller.signal,
        credentials: "include",
      });
      const json = await res.json().catch(() => null);
      if (!res.ok || json?.success === false) {
        const info = parseError(res.status, json, res.headers);
        // OUTCOME_UNKNOWN on a write is safe to retry with the same key.
        if (isWrite && info.code === "OUTCOME_UNKNOWN" && attempt < attempts) {
          lastErr = new ApiError(info);
          continue;
        }
        throw new ApiError(info);
      }
      return { data: json?.data as T, message: json?.message };
    } catch (err) {
      if (err instanceof ApiError) throw err;
      if (opts.signal?.aborted) throw new ApiError({ ...CLIENT_ERRORS.TIMEOUT, status: 0 }); // caller cancelled
      lastErr = err; // no response: outcome unknown, retry writes with the same key
      if (attempt === attempts) throw new ApiError(toUserError(err));
    } finally {
      clearTimeout(timer);
    }
  }
  throw new ApiError(toUserError(lastErr));
}

// ── Presentation ─────────────────────────────────────────────────────────────

export interface Presenter {
  toast(kind: "error" | "success" | "info", message: string, opts?: { retry?: () => void; reference?: string }): void;
  setFieldErrors?(fields: Record<string, string>): void;
  redirectToSignIn?(message: string): void;
  showUpgrade?(message: string): void;
}

/**
 * Shows one notification per failure. Identical codes within `windowMs` are
 * collapsed, so ten requests failing on a dropped connection give one toast.
 */
export function createErrorHandler(p: Presenter, windowMs = 4000) {
  const recent = new Map<string, number>();
  let redirecting = false;

  return function handle(err: unknown, retry?: () => void) {
    const e = toUserError(err);
    const now = Date.now();
    const dedupeKey = e.code === "VALIDATION_FAILED" ? `${e.code}:${e.message}` : e.code;
    if ((recent.get(dedupeKey) ?? 0) > now - windowMs) return e;
    recent.set(dedupeKey, now);

    switch (e.action) {
      case "fix_fields":
        if (Object.keys(e.fields).length && p.setFieldErrors) {
          p.setFieldErrors(e.fields);
          break;
        }
        p.toast("error", e.message);
        break;
      case "sign_in":
        if (!redirecting) {
          redirecting = true;
          p.redirectToSignIn ? p.redirectToSignIn(e.message) : p.toast("error", e.message);
        }
        break;
      case "upgrade":
        p.showUpgrade ? p.showUpgrade(e.message) : p.toast("info", e.message);
        break;
      case "wait":
        p.toast("info", e.message);
        break;
      default:
        p.toast("error", e.message, {
          retry: e.retryable ? retry : undefined,
          reference: e.status >= 500 ? e.requestId?.slice(0, 8).toUpperCase() : undefined,
        });
    }
    return e;
  };
}

// Example
//
//   const handleError = createErrorHandler({ toast, setFieldErrors: form.setErrors, redirectToSignIn, showUpgrade });
//   const key = crypto.randomUUID();                       // once per "Record sale" click
//   const save = () => apiRequest<Sale>(API, "POST", "/api/v1/sales", draft, { idempotencyKey: key, token })
//     .then(r => toast("success", r.message ?? "Changes saved successfully."))
//     .catch(err => handleError(err, save));               // Retry reuses the same key
