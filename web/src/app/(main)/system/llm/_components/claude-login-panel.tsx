"use client";

import { useCallback, useEffect, useState } from "react";

import { ExternalLinkIcon, Loader2Icon, RefreshCwIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { ClaudeCLILogin, ClaudeCLIStatus } from "@/lib/types";

const POLL_MS = 15000;
const LOGIN_POLL_MS = 1500;

/**
 * Login state of the local Claude Code CLI (subscription OAuth), with an
 * in-UI sign-in. The server drives the official `claude auth login`: it shows
 * the sign-in link the CLI printed, and the code pasted back is handed to the
 * CLI. Nothing of the OAuth flow is implemented here.
 */
export function ClaudeLoginPanel() {
  const [status, setStatus] = useState<ClaudeCLIStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [login, setLogin] = useState<ClaudeCLILogin>({ state: "idle" });
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      setStatus(await api.claudeCLIStatus());
    } catch (e) {
      setStatus({ installed: false, logged_in: false, error: (e as Error).message });
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
    const id = window.setInterval(() => void refresh(), POLL_MS);
    return () => window.clearInterval(id);
  }, [refresh]);

  // While a sign-in is in progress, follow it; refresh the status once it ends.
  const active = login.state === "starting" || login.state === "awaiting_code";
  useEffect(() => {
    if (!active) return;
    const id = window.setInterval(async () => {
      try {
        const next = await api.claudeCLILogin();
        setLogin(next);
        if (next.state === "done") void refresh();
      } catch {
        /* transient; the next tick retries */
      }
    }, LOGIN_POLL_MS);
    return () => window.clearInterval(id);
  }, [active, refresh]);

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

  const start = () => run(api.claudeCLILoginStart, (r) => setLogin(r));
  const cancel = () =>
    run(api.claudeCLILoginCancel, (r) => {
      setLogin(r);
      setCode("");
    });
  const submit = () =>
    run(
      () => api.claudeCLILoginCode(code.trim()),
      (r) => {
        setLogin(r);
        setCode("");
      },
    );
  const logout = () =>
    run(api.claudeCLILogout, () => {
      setLogin({ state: "idle" });
      void refresh();
    });

  let badge = <Badge variant="outline">{t("Checking…")}</Badge>;
  let detail: string | null = null;
  if (status) {
    if (!status.installed) {
      badge = <Badge variant="destructive">{t("CLI not found")}</Badge>;
      detail = status.error ?? t("The claude command is not installed for the server user.");
    } else if (!status.logged_in) {
      badge = <Badge variant="destructive">{t("Not logged in")}</Badge>;
      detail = status.error ?? null;
    } else {
      badge = <Badge variant="default">{t("Logged in")}</Badge>;
      const bits = [status.subscription_type, status.plan_tier].filter(Boolean).join(" · ");
      const exp = status.login_expires_at ? new Date(status.login_expires_at).toLocaleString() : "";
      detail = [bits, exp ? t("expires {date}", { date: exp }) : ""].filter(Boolean).join(" — ") || null;
    }
  }

  return (
    <div className="grid gap-2 rounded-lg border p-3">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <span className="font-medium text-sm">{t("Claude subscription")}</span>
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
      {detail && <p className="break-words text-muted-foreground text-xs">{detail}</p>}

      {login.state === "starting" && (
        <p className="flex items-center gap-2 text-muted-foreground text-xs">
          <Loader2Icon className="size-3 animate-spin" />
          {t("Starting sign-in…")}
        </p>
      )}
      {login.state === "awaiting_code" && (
        <div className="grid gap-2">
          <p className="text-xs">{t("1. Open the sign-in page and approve access, then copy the code it shows.")}</p>
          {login.url && (
            <a
              href={login.url}
              target="_blank"
              rel="noreferrer noopener"
              className="inline-flex items-center gap-1 break-all text-primary text-xs underline"
            >
              <ExternalLinkIcon className="size-3 shrink-0" />
              {login.url}
            </a>
          )}
          <p className="text-xs">{t("2. Paste the code here.")}</p>
          <div className="flex gap-2">
            <Input
              className="font-mono"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder={t("Authorization code")}
              autoComplete="off"
              spellCheck={false}
              data-1p-ignore="true"
              data-lpignore="true"
            />
            <Button type="button" onClick={() => void submit()} disabled={busy || !code.trim()}>
              {t("Submit")}
            </Button>
          </div>
        </div>
      )}
      {login.state === "failed" && (
        <p className="break-words text-destructive text-xs">{login.error || t("Sign-in failed")}</p>
      )}
      {login.state === "done" && !status?.logged_in && (
        <p className="text-muted-foreground text-xs">{t("Sign-in finished; checking the login…")}</p>
      )}

      <div className="flex flex-wrap gap-2">
        {active ? (
          <Button type="button" variant="outline" size="sm" onClick={() => void cancel()} disabled={busy}>
            {t("Cancel sign-in")}
          </Button>
        ) : (
          <>
            {status?.installed && (
              <Button
                type="button"
                variant={status.logged_in ? "outline" : "default"}
                size="sm"
                onClick={() => void start()}
                disabled={busy}
              >
                {status.logged_in ? t("Sign in again") : t("Sign in")}
              </Button>
            )}
            {status?.logged_in && (
              <Button type="button" variant="outline" size="sm" onClick={() => void logout()} disabled={busy}>
                {t("Sign out")}
              </Button>
            )}
          </>
        )}
      </div>

      <p className="text-muted-foreground text-xs">
        {t(
          "Calls run through the local Claude Code CLI on this server and draw on the subscription's usage window. Each turn starts a fresh CLI process; tools are still run by ARTEX itself, so approvals, guards and the sandbox apply as usual.",
        )}
      </p>
    </div>
  );
}
