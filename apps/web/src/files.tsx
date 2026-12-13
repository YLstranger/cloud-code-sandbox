import { useState } from "react";
import {
  Pencil,
  Trash2,
  FilePlus2,
  FolderOpen,
  FileCode2,
  FileText,
  X,
} from "lucide-react";
import { Button } from "./components/ui/button";
import { Dialog } from "./components/ui/dialog";
import { Notice } from "./common";
import { validEntry, validatePath, type Workspace } from "./model";

type Operation = { kind: "add" } | { kind: "rename" | "delete"; path: string };

export function useFiles(workspace: Workspace) {
  const [files, setFiles] = useState(workspace.files);
  const [entry, setEntry] = useState(workspace.entry);
  const [current, setCurrent] = useState(workspace.entry);
  const [tabs, setTabs] = useState([workspace.entry]);
  const [dialog, setDialog] = useState<Operation>();
  const paths = Object.keys(files).sort();
  const entries = paths.filter((path) => validEntry(path, workspace.language));

  function open(path: string) {
    setCurrent(path);
    setTabs((prev) => (prev.includes(path) ? prev : [...prev, path]));
  }
  function change(path: string, text: string) {
    setFiles((previous) => ({ ...previous, [path]: text }));
  }
  function close(path: string) {
    const remaining = tabs.filter((p) => p !== path);
    if (remaining.length === 0) return;
    setTabs(remaining);
    if (path === current) setCurrent(remaining.at(-1)!);
  }
  function apply(path: string) {
    if (!dialog) return;
    if (dialog.kind === "add") {
      change(path, "");
      open(path);
      if (!entry && validEntry(path, workspace.language)) setEntry(path);
    } else {
      const next = { ...files };
      delete next[dialog.path];
      if (dialog.kind === "rename") {
        next[path] = files[dialog.path];
        setTabs([...tabs.filter((p) => p !== dialog.path), path]);
        setCurrent(path);
      } else {
        const remaining = tabs.filter((p) => p !== dialog.path);
        const fallback = remaining.at(-1) || Object.keys(next)[0];
        setTabs(remaining.length ? remaining : [fallback]);
        if (current === dialog.path) setCurrent(fallback);
      }
      if (dialog.path === entry) {
        const first = Object.keys(next).find((p) =>
          validEntry(p, workspace.language),
        );
        setEntry(
          dialog.kind === "rename" && validEntry(path, workspace.language)
            ? path
            : first || "",
        );
      }
      setFiles(next);
    }
    setDialog(undefined);
  }
  return {
    files,
    entry,
    setEntry,
    current,
    tabs,
    dialog,
    setDialog,
    paths,
    entries,
    open,
    change,
    close,
    apply,
  };
}

type Buffers = ReturnType<typeof useFiles>;
function FileIcon({ path }: { path: string }) {
  if (path.endsWith(".py")) return <FileCode2 className="text-blue-600" />;
  if (path.endsWith(".js")) return <FileCode2 className="text-amber-600" />;
  return <FileText className="text-muted" />;
}

function FileDialog({
  buffers,
  dialog,
}: {
  buffers: Buffers;
  dialog: Operation;
}) {
  const [input, setInput] = useState(dialog.kind === "add" ? "" : dialog.path);
  const [error, setError] = useState<string>();
  const title = { add: "新建文件", rename: "重命名文件", delete: "删除文件" }[
    dialog.kind
  ];
  const close = () => buffers.setDialog(undefined);
  return (
    <Dialog title={title} close={close}>
      <form
        className="grid gap-5"
        onSubmit={(e) => {
          e.preventDefault();
          if (dialog.kind !== "delete") {
            const existing = buffers.paths.filter(
              (p) => dialog.kind !== "rename" || p !== dialog.path,
            );
            const problem = validatePath(input.trim(), existing);
            if (problem) return setError(problem);
          }
          buffers.apply(input.trim());
        }}
      >
        {dialog.kind !== "delete" ? (
          <label>
            文件路径
            <input
              className="field mt-2 font-mono"
              placeholder="例如 lib/utils.py"
              value={input}
              required
              onChange={(e) => setInput(e.target.value)}
            />
          </label>
        ) : (
          <p className="text-sm break-all">
            确认删除文件「{dialog.path}」？保存后无法撤销。
          </p>
        )}
        <Notice error={error} />
        <div className="flex justify-end gap-2">
          <Button variant="outline" onClick={close}>
            取消
          </Button>
          <Button
            type="submit"
            variant={dialog.kind === "delete" ? "destructive" : "default"}
          >
            {dialog.kind === "delete" ? "确认删除" : "确定"}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export function Explorer({
  buffers,
  disabled,
  hide,
}: {
  buffers: Buffers;
  disabled: boolean;
  hide: () => void;
}) {
  const { paths, dialog, setDialog } = buffers;
  const directories = new Set<string>();
  return (
    <>
      <div className="explorer-top">
        <span>文件 · {paths.length} / 20</span>
        <Button
          variant="ghost"
          size="icon"
          title="新建文件"
          aria-label="新建文件"
          disabled={disabled || paths.length >= 20}
          onClick={() => setDialog({ kind: "add" })}
        >
          <FilePlus2 />
        </Button>
      </div>
      <div className="file-tree">
        {paths.map((path) => {
          const parts = path.split("/");
          const name = parts.pop()!;
          return (
            <div key={path}>
              {parts.map((part, i) => {
                const dir = parts.slice(0, i + 1).join("/");
                if (directories.has(dir)) return null;
                directories.add(dir);
                return (
                  <div
                    key={dir}
                    className="folder"
                    style={{ paddingLeft: 9 + i * 12 }}
                  >
                    <FolderOpen />
                    {part}
                  </div>
                );
              })}
              <div className="file-row" data-active={path === buffers.current}>
                <button
                  title={path}
                  style={{ paddingLeft: 9 + parts.length * 12 }}
                  onClick={() => {
                    buffers.open(path);
                    hide();
                  }}
                >
                  <FileIcon path={path} />
                  <span className="truncate">{name}</span>
                </button>
                <div>
                  <Button
                    variant="ghost"
                    size="icon"
                    title="重命名"
                    aria-label={`重命名 ${path}`}
                    disabled={disabled}
                    onClick={() => setDialog({ kind: "rename", path })}
                  >
                    <Pencil />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    title="删除"
                    aria-label={`删除 ${path}`}
                    disabled={disabled || paths.length < 2}
                    onClick={() => setDialog({ kind: "delete", path })}
                  >
                    <Trash2 />
                  </Button>
                </div>
              </div>
            </div>
          );
        })}
      </div>
      {dialog && <FileDialog buffers={buffers} dialog={dialog} />}
    </>
  );
}

export function Tabs({
  buffers,
  saved,
}: {
  buffers: Buffers;
  saved: Workspace;
}) {
  return (
    <div className="file-tabs">
      {buffers.tabs.map((path) => (
        <div key={path} data-active={buffers.current === path}>
          <button title={path} onClick={() => buffers.open(path)}>
            <FileIcon path={path} />
            <span className="truncate">{path}</span>
            {saved.files[path] !== buffers.files[path] && (
              <span className="dot" />
            )}
          </button>
          {buffers.tabs.length > 1 && (
            <Button
              size="icon"
              variant="ghost"
              aria-label={`关闭 ${path}`}
              onClick={() => buffers.close(path)}
            >
              <X />
            </Button>
          )}
        </div>
      ))}
    </div>
  );
}
