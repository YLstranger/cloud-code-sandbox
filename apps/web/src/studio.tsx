import { useEffect, useRef, useState } from "react";
import { Link, useBlocker, useParams, useSearchParams } from "react-router-dom";
import { useQueryClient, useQuery, useMutation } from "@tanstack/react-query";
import { ArrowLeft, Files, History, Play, Save, Square, X } from "lucide-react";
import { api } from "@sandbox/api-client";
import { Button } from "./components/ui/button";
import { Dialog } from "./components/ui/dialog";
import { Language, Loading, Notice, Status } from "./common";
import {
  active,
  ApiError,
  byID,
  displayDate,
  duration,
  reasonLabel,
  request,
  validateCode,
  type Workspace,
  type Run,
} from "./model";
import { Explorer, Tabs, useFiles } from "./files";
import Editor from "./editor";
import Console, { type Tab } from "./console";
import "./studio.css";

function useLeaveWarning(unsaved: boolean) {
  useBlocker(
    ({ currentLocation, nextLocation }) =>
      unsaved &&
      currentLocation.pathname !== nextLocation.pathname &&
      !window.confirm("编辑内容尚未保存，离开将丢失这些修改。确认离开？"),
  );
  useEffect(() => {
    if (!unsaved) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = true;
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [unsaved]);
}

function HistoryList({
  rows,
  selected,
  choose,
}: {
  rows: Run[];
  selected?: string;
  choose: (id: string) => void;
}) {
  return (
    <div className="history-list">
      {!rows.length && (
        <p className="p-3 text-sm text-muted">还没有运行记录。</p>
      )}
      {rows.map((run) => (
        <button
          key={run.id}
          aria-pressed={run.id === selected}
          onClick={() => choose(run.id)}
        >
          <span className="flex items-center justify-between gap-2">
            <Status status={run.status} cancelling={run.cancelRequested} />
            <span className="font-mono">{duration(run)}</span>
          </span>
          <time>{displayDate(run.createdAt)}</time>
          <span className="truncate">
            退出码 {run.exitCode ?? "—"} · {reasonLabel(run.reason)}
          </span>
        </button>
      ))}
    </div>
  );
}

function Workbench({ initial }: { initial: Workspace }) {
  const client = useQueryClient();
  const [saved, setSaved] = useState(initial);
  const { id, language } = saved;
  const buffers = useFiles(initial);
  const { files, entry } = buffers;
  const dirty =
    entry !== saved.entry ||
    Object.keys(files).length !== Object.keys(saved.files).length ||
    buffers.paths.some((p) => files[p] !== saved.files[p]);
  const [page, setPage] = useState<"files" | "history">("files");
  const [drawer, setDrawer] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [stdin, changeInput] = useState("");
  const [tab, setTab] = useState<Tab>("stdout");
  const [retrying, setRetrying] = useState<Run>();
  const [search, setSearch] = useSearchParams();
  const history = useQuery({
    queryKey: ["history", id],
    queryFn: () => request(api.GET("/api/workspaces/{id}/runs", byID(id))),
    refetchInterval: (q) =>
      q.state.data?.some((r) => active(r.status)) ? 3500 : 12000,
  });
  const selected = search.get("run") || history.data?.[0]?.id;
  const runQuery = useQuery({
    queryKey: ["run", selected],
    enabled: !!selected,
    queryFn: async () => {
      const result = await request(api.GET("/api/runs/{id}", byID(selected!)));
      if (result.workspaceId !== id)
        throw new Error("此记录不属于当前工作区。");
      return result;
    },
    refetchInterval: (q) => {
      if (q.state.error instanceof ApiError && q.state.error.status === 404)
        return false;
      return !q.state.data ||
        active(q.state.data.status) ||
        !q.state.data.cleaned
        ? 2500
        : false;
    },
  });
  const run = runQuery.data?.workspaceId === id ? runQuery.data : undefined;

  function choose(runID: string) {
    setSearch({ run: runID }, { replace: true });
    setTab("stdout");
    setDrawer(false);
  }
  function refresh(result: Run) {
    client.setQueryData(["run", result.id], result);
    client.invalidateQueries({ queryKey: ["history", id] });
    client.invalidateQueries({ queryKey: ["workspaces"] });
  }

  const cancel = useMutation({
    mutationFn: (runID: string) =>
      request(api.POST("/api/runs/{id}/cancel", byID(runID))),
    onSuccess: refresh,
  });

  // A retry after a lost response must reuse the original per-user key.
  const keys = useRef(new Map<string, string>());
  const operation = useMutation({
    mutationFn: async (action: "save" | "run" | { retry: string }) => {
      let revision = saved.revision;
      if (typeof action === "string") {
        const invalid = validateCode(
          files,
          entry,
          language,
          action === "run" ? stdin : "",
        );
        if (invalid) throw new Error(invalid);
        if (dirty) {
          const result = await request(
            api.PUT("/api/workspaces/{id}", {
              ...byID(id),
              body: { name: saved.name, files, entry, revision },
            }),
          );
          setSaved(result);
          client.setQueryData(["workspace", id], result);
          client.invalidateQueries({ queryKey: ["workspaces"] });
          revision = result.revision;
        }
        if (action === "save") return;
      }
      const body = { revision, entry, stdin };
      const fingerprint =
        typeof action === "string" ? JSON.stringify(body) : action.retry;
      const key = keys.current.get(fingerprint) || crypto.randomUUID();
      keys.current.set(fingerprint, key);
      const header = { "Idempotency-Key": key };
      const signal = AbortSignal.timeout(20000);
      const result = await (typeof action === "string"
        ? request(
            api.POST("/api/workspaces/{id}/runs", {
              params: { path: { id }, header },
              body,
              signal,
            }),
          )
        : request(
            api.POST("/api/runs/{id}/retry", {
              params: { path: { id: action.retry }, header },
              signal,
            }),
          ));
      keys.current.delete(fingerprint);
      if (typeof action === "string") changeInput("");
      return result;
    },
    onSuccess: (result) => {
      if (!result) return;
      refresh(result);
      choose(result.id);
    },
    onError: () => client.invalidateQueries({ queryKey: ["history", id] }),
  });
  const busy = operation.isPending;
  const conflict =
    operation.error instanceof ApiError && operation.error.code === "conflict";
  useLeaveWarning(dirty || busy);
  useEffect(() => {
    function save(e: KeyboardEvent) {
      if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== "s") return;
      e.preventDefault();
      if (dirty && !busy && !buffers.dialog && !retrying)
        operation.mutate("save");
    }
    window.addEventListener("keydown", save, true);
    return () => window.removeEventListener("keydown", save, true);
  }, [dirty, busy, buffers.dialog, retrying, operation]);

  const selectedActive = run && active(run.status);
  return (
    <main className="studio">
      <header className="toolstrip">
        <Link to="/" title="返回工作区" aria-label="返回工作区">
          <ArrowLeft size={18} />
          <img width="28" height="28" src="/mark.svg" alt="" />
        </Link>
        <h1 title={saved.name}>{saved.name}</h1>
        <Language language={language} />
        <label className="entry">
          入口
          <select
            aria-label="入口文件"
            disabled={busy}
            value={entry}
            onChange={(event) => buffers.setEntry(event.target.value)}
          >
            {!entry && <option value="">请选择</option>}
            {buffers.entries.map((path) => (
              <option key={path}>{path}</option>
            ))}
          </select>
        </label>
        <span className="save-state" role="status">
          {busy ? "提交中…" : dirty ? "未保存" : `已保存 · r${saved.revision}`}
        </span>
        <Button
          variant="outline"
          size="sm"
          disabled={busy || !dirty}
          onClick={() => operation.mutate("save")}
          title="保存 (Ctrl+S)"
        >
          <Save />
          保存
        </Button>
        <Button
          size="sm"
          disabled={busy}
          onClick={() => operation.mutate("run")}
        >
          <Play fill="currentColor" />
          运行当前代码
        </Button>
        {selectedActive && (
          <Button
            size="sm"
            variant="outline"
            className="text-rose-700"
            disabled={run.cancelRequested || cancel.isPending}
            onClick={() => cancel.mutate(run.id)}
          >
            <Square />
            {run.cancelRequested ? "取消中" : "取消运行"}
          </Button>
        )}
        <Button
          variant="ghost"
          size="icon"
          className="mobile-toggle"
          aria-label="文件和历史"
          onClick={() => setDrawer(!drawer)}
        >
          <Files />
        </Button>
      </header>
      <Notice error={operation.error || cancel.error} />
      {conflict && (
        <div className="conflict">
          <span>已保留本地草稿。请先复制需要的改动，再重新加载。</span>
          <Button size="sm" variant="outline" onClick={() => location.reload()}>
            重新加载服务器版本
          </Button>
        </div>
      )}
      <div className="studio-body" data-expanded={expanded}>
        {drawer && (
          <button
            aria-label="收起文件和历史"
            className="drawer-overlay"
            onClick={() => setDrawer(false)}
          />
        )}
        <aside className="side" data-drawer={drawer}>
          <div className="panel-tabs">
            <button
              aria-pressed={page === "files"}
              onClick={() => setPage("files")}
            >
              <Files size={15} />
              文件
            </button>
            <button
              aria-pressed={page === "history"}
              onClick={() => setPage("history")}
            >
              <History size={15} />
              运行历史
            </button>
            <Button
              variant="ghost"
              size="icon"
              className="mobile-toggle"
              aria-label="关闭侧栏"
              onClick={() => setDrawer(false)}
            >
              <X />
            </Button>
          </div>
          {page === "files" ? (
            <Explorer
              buffers={buffers}
              disabled={busy}
              hide={() => setDrawer(false)}
            />
          ) : (
            <>
              <Notice error={history.error} retry={history.refetch} />
              {history.isPending ? (
                <Loading />
              ) : (
                <HistoryList
                  rows={history.data || []}
                  selected={selected}
                  choose={choose}
                />
              )}
            </>
          )}
        </aside>
        <div className="main-panes">
          <section className="edit-panel">
            <Tabs buffers={buffers} saved={saved} />
            <Editor
              files={files}
              active={buffers.current}
              change={buffers.change}
              readOnly={busy}
            />
          </section>
          <Console
            tab={tab}
            onTab={setTab}
            stdin={stdin}
            changeInput={changeInput}
            run={run}
            loading={history.isPending || (!!selected && runQuery.isPending)}
            error={runQuery.error || history.error}
            busy={busy}
            retry={() => setRetrying(run)}
            expanded={expanded}
            expand={() => setExpanded(!expanded)}
          />
        </div>
      </div>
      {retrying && (
        <Dialog title="按旧快照重跑" close={() => setRetrying(undefined)}>
          <p className="text-sm/6">
            将使用 {displayDate(retrying.createdAt)}{" "}
            的代码快照、入口文件和标准输入，创建一条新运行记录。当前编辑内容不会提交。
          </p>
          <div className="mt-6 flex justify-end gap-3">
            <Button variant="outline" onClick={() => setRetrying(undefined)}>
              取消
            </Button>
            <Button
              onClick={() => {
                operation.mutate({ retry: retrying.id });
                setRetrying(undefined);
              }}
            >
              确认重跑
            </Button>
          </div>
        </Dialog>
      )}
    </main>
  );
}

export default function Studio() {
  const id = useParams().id!;
  const workspace = useQuery({
    queryKey: ["workspace", id],
    queryFn: () => request(api.GET("/api/workspaces/{id}", byID(id))),
    gcTime: 0,
  });
  if (workspace.isPending) return <Loading />;
  if (workspace.error)
    return (
      <div className="p-6">
        <Link to="/">返回工作区</Link>
        <Notice error={workspace.error} retry={workspace.refetch} />
      </div>
    );
  return <Workbench key={id} initial={workspace.data} />;
}
