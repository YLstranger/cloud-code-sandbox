import { api, type components } from "@sandbox/api-client";

type Schemas = components["schemas"];
export type User = Schemas["User"];
export type Workspace = Schemas["Workspace"];
export type Template = Schemas["Template"];
export type Run = Schemas["Run"];
export type RunEvent = Schemas["RunEvent"];

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

export async function request<T>(
  pending: Promise<{ data?: T; error?: unknown; response: Response }>,
): Promise<T> {
  let result;
  try {
    result = await pending;
  } catch {
    throw new Error("无法连接服务，请检查网络后重试。");
  }
  if (!result.response.ok) {
    const { status } = result.response;
    const error = result.error as
      | { code?: string; message?: string }
      | undefined;
    if (status === 401 && !result.response.url.endsWith("/login")) {
      window.dispatchEvent(new Event("session-expired"));
    }
    throw new ApiError(
      status,
      error?.code || "",
      error?.message || `请求失败（${status}），请稍后重试。`,
    );
  }
  return result.data as T;
}

export async function currentUser() {
  try {
    return await request(api.GET("/api/me"));
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) return null;
    throw error;
  }
}

export const byID = (id: string) => ({ params: { path: { id } } });

export function languageLabel(value: string) {
  return value === "node" ? "Node.js" : value === "python" ? "Python" : value;
}

const statusLabels: Record<string, string> = {
  queued: "排队中",
  starting: "准备中",
  running: "运行中",
  succeeded: "成功",
  failed: "失败",
  cancelled: "已取消",
  timed_out: "超时",
  lost: "失联",
  cancelling: "取消中",
};

export function active(status: string) {
  return ["queued", "starting", "running"].includes(status);
}

export function statusLabel(status?: string, cancelling = false) {
  if (!status) return "尚未运行";
  return cancelling && active(status)
    ? "取消中"
    : statusLabels[status] || status;
}

export const displayDate = (date?: string | null) =>
  date ? new Date(date).toLocaleString("zh-CN", { hour12: false }) : "—";

export function duration(run: Pick<Run, "startedAt" | "finishedAt">) {
  if (!run.startedAt || !run.finishedAt) return "—";
  const ms = Date.parse(run.finishedAt) - Date.parse(run.startedAt);
  return ms < 1000 ? `${ms} ms` : `${(ms / 1000).toFixed(2)} s`;
}

export function reasonLabel(reason?: string | null) {
  if (!reason) return "—";
  const labels: Record<string, string> = {
    output_limit: "输出超过限制",
    memory_limit: "内存超过限制",
    oom: "内存超过限制",
    timeout: "运行超时",
    nonzero_exit: "程序以非零状态退出",
    cancelled: "用户取消",
    preparation_failed: "环境准备失败",
    runner_lost: "执行节点失联",
    lease_expired: "执行节点租约到期，结果无法确认",
    invalid_template: "原运行模板或策略已不可用",
    completed: "正常结束",
    log_error: "日志采集失败",
  };
  return labels[reason] ? `${labels[reason]} · ${reason}` : reason;
}

export const byteLength = (text: string) =>
  new TextEncoder().encode(text).length;
export function validEntry(path: string, language: string) {
  return path.endsWith(language === "python" ? ".py" : ".js");
}

export function validatePath(path: string, existing: string[]) {
  if (
    byteLength(path) > 160 ||
    path.split("/").some((p) => !/^[\p{L}\p{N}_][\p{L}\p{N}_.-]*$/u.test(p))
  ) {
    return "请使用 160 字节以内的相对路径，例如 lib/utils.py。名称以字母、数字或下划线开头。";
  }
  if (
    existing.some(
      (name) =>
        name === path ||
        name.startsWith(path + "/") ||
        path.startsWith(name + "/"),
    )
  ) {
    return "文件或同名目录已存在。";
  }
}

export function validateCode(
  files: Record<string, string>,
  entry: string,
  language: string,
  stdin = "",
) {
  const names = Object.keys(files);
  if (names.length < 1 || names.length > 20)
    return "每个工作区需要 1 到 20 个文件。";
  if (!names.includes(entry) || !validEntry(entry, language))
    return "请选择当前语言可运行的入口文件。";
  if (Object.values(files).some((text) => text.includes("\0")))
    return "源码只能包含不含空字符的 UTF-8 文本。";
  if (Object.values(files).some((text) => byteLength(text) > 64 * 1024))
    return "单个文件不能超过 64 KiB。";
  if (
    Object.values(files).reduce((sum, text) => sum + byteLength(text), 0) >
    256 * 1024
  ) {
    return "文件总大小超过 256 KiB，请精简后重试。";
  }
  if (byteLength(stdin) > 64 * 1024)
    return "标准输入超过 64 KiB，请精简后重试。";
}
