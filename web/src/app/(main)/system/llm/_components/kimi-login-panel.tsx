"use client";

import { useCallback, useEffect, useState } from "react";

import { ExternalLinkIcon, Loader2Icon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { KimiOAuthLogin, KimiOAuthStatus } from "@/lib/types";

const POLL_MS = 15000;
const LOGIN_POLL_MS = 2000;

/**
 * Kimi Code subscription sign-in (OAuth device flow). The server holds the
 * token and refreshes it; this panel only shows the approval link and the
 * resulting state. Approval happens on kimi.com (a Google-registered Kimi
 * account signs in with Google there).
 */
export function KimiLoginPanel() {
  const [status, setStatus] = useState<KimiOAuthStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [login, setLogin] = useState<KimiOAuthLogin>({ phase: "idle" });
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      setStatus(await api.kimiOAuthStatus());
    } catch {
      setStatus({ signed_in: false });
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
    const id = window.setInterval(() => void refresh(), POLL_MS);
    return () => window.clearInterval(id);
  }, [refresh]);

  const pending = login.phase === "pending";
  useEffect(() => {
    if (!pending) return;
    const id = window.setInterval(async () => {
      try {
        const next = await api.kimiOAuthLogin();
        setLogin(next);
        if (next.phase === "done") void refresh();
      } catch {
        /* transient; the next tick retries */
      }
    }, LOGIN_POLL_MS);
    return () => window.clearInterval(id);
  }, [pending, refresh]);

  async function run<T>(fn: () => Promise<T>, onOk: (r: T) => void) {
    setBusy(true);
    try {
      onOk(await fn());
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
    }
  }

  const start = () => run(api.kimiOAuthLoginStart, (r) => setLogin(r));
  const cancel = () => run(api.kimiOAuthLoginCancel, (r) => setLogin(r));
  const logout = () =>
    run(api.kimiOAuthLogout, () => {
      setLogin({ phase: "idle" });
      void refresh();
    });

  const signedIn = !!status?.signed_in;
  const badge = status ? (
    signedIn ? (
      <Badge variant="default">{t("Logged in")}</Badge>
    ) : (
      <Badge variant="destructive">{t("Not logged in")}</Badge>
    )
  ) : (
    <Badge variant="outline">{t("Checking…")}</Badge>
  );

  return (
    <div className="grid gap-2 rounded-lg border p-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="font-medium text-sm">{t("Kimi subscription")}</span>
          {badge}
        </div>
        <Button
          type="button"
          variant="ghost"
          size="icon"
          onClick={() => void refresh()}
          disabled={loading}
          title={t("Refresh")}
        >
          {loading ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
        </Button>
      </div>

      {pending && (
        <div className="grid gap-2">
          <p className="text-xs">
            {t("Open the sign-in page and approve access with your Kimi account. This page updates by itself.")}
          </p>
          {login.verification_url && (
            <a
              href={login.verification_url}
              target="_blank"
              rel="noreferrer noopener"
              className="inline-flex items-center gap-1 break-all text-primary text-xs underline"
            >
              <ExternalLinkIcon className="size-3 shrink-0" />
              {login.verification_url}
            </a>
          )}
          {login.user_code && (
            <p className="font-mono text-xs">
              {t("Code")}: {login.user_code}
            </p>
          )}
          <p className="flex items-center gap-2 text-muted-foreground text-xs">
            <Loader2Icon className="size-3 animate-spin" />
            {t("Waiting for approval…")}
          </p>
        </div>
      )}
      {login.phase === "error" && (
        <p className="break-words text-destructive text-xs">{login.error || t("Sign-in failed")}</p>
      )}

      <div className="flex flex-wrap gap-2">
        {pending ? (
          <Button type="button" variant="outline" size="sm" onClick={() => void cancel()} disabled={busy}>
            {t("Cancel sign-in")}
          </Button>
        ) : (
          <>
            <Button
              type="button"
              variant={signedIn ? "outline" : "default"}
              size="sm"
              onClick={() => void start()}
              disabled={busy}
            >
              {signedIn ? t("Sign in again") : t("Sign in")}
            </Button>
            {signedIn && (
              <Button type="button" variant="outline" size="sm" onClick={() => void logout()} disabled={busy}>
                {t("Sign out")}
              </Button>
            )}
          </>
        )}
      </div>

      <p className="text-muted-foreground text-xs">
        {t(
          "The sign-in is stored on this server and refreshed automatically. Requests identify themselves as the official kimi-cli client, because Kimi rejects other clients; using a subscription outside Kimi's own client may breach its terms.",
        )}
      </p>
    </div>
  );
}
