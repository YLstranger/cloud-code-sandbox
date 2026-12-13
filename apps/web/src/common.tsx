import {
  LoaderCircle,
  CircleAlert,
  LogOut,
  CircleUserRound,
} from "lucide-react";
import { useMutation } from "@tanstack/react-query";
import { api } from "@sandbox/api-client";
import { Button } from "./components/ui/button";
import { languageLabel, request, statusLabel, type User } from "./model";

export function Brand() {
  return (
    <span className="brand">
      <img src="/mark.svg" alt="" width="34" height="34" />
      云栈<span>Cloud Sandbox</span>
    </span>
  );
}

export function Loading({ children = "加载中…" }: { children?: string }) {
  return (
    <div
      role="status"
      className="flex min-h-40 items-center justify-center gap-2 text-sm text-muted"
    >
      <LoaderCircle className="size-4 animate-spin" />
      {children}
    </div>
  );
}

export function Notice({
  error,
  retry,
}: {
  error?: Error | string | null;
  retry?: () => void;
}) {
  if (!error) return null;
  return (
    <div role="alert" className="notice">
      <CircleAlert size={16} />
      <span>{typeof error === "string" ? error : error.message}</span>
      {retry && (
        <Button size="sm" variant="outline" onClick={retry}>
          重试
        </Button>
      )}
    </div>
  );
}

export function Language({ language }: { language: string }) {
  return (
    <span className="inline-flex items-center gap-2">
      <span aria-hidden="true" className={`lang-icon ${language}`}>
        {language === "node" ? "JS" : "Py"}
      </span>
      {languageLabel(language)}
    </span>
  );
}

export function Status({
  status,
  cancelling,
}: {
  status?: string;
  cancelling?: boolean;
}) {
  return (
    <span className="status" data-status={status}>
      {statusLabel(status, cancelling)}
    </span>
  );
}

export function Account({ user }: { user: User }) {
  const logout = useMutation({
    mutationFn: () => request(api.POST("/api/logout")),
    onSuccess: () => {
      window.dispatchEvent(new Event("session-expired"));
    },
  });
  return (
    <div className="flex items-center gap-3">
      <CircleUserRound size={19} className="text-muted" />
      <span className="max-w-40 truncate text-sm">{user.username}</span>
      <Button
        size="icon"
        variant="ghost"
        aria-label="退出登录"
        title="退出登录"
        disabled={logout.isPending}
        onClick={() => logout.mutate()}
      >
        <LogOut />
      </Button>
      <Notice error={logout.error} />
    </div>
  );
}
