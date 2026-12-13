import { useState } from "react";
import { Link, useNavigate, useOutletContext } from "react-router-dom";
import {
  Pencil,
  Plus,
  Search,
  Trash2,
  ArrowRight,
  FolderOpen,
} from "lucide-react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@sandbox/api-client";
import { Account, Brand, Language, Loading, Notice, Status } from "./common";
import { Button } from "./components/ui/button";
import { Dialog } from "./components/ui/dialog";
import {
  active,
  byID,
  displayDate,
  request,
  type User,
  type Workspace,
} from "./model";

type Action =
  | { kind: "create" }
  | { kind: "rename" | "delete"; workspace: Workspace };

function WorkspaceDialog({
  action,
  close,
}: {
  action: Action;
  close: () => void;
}) {
  const cache = useQueryClient();
  const navigate = useNavigate();
  const templates = useQuery({
    queryKey: ["templates"],
    queryFn: () => request(api.GET("/api/templates")),
    enabled: action.kind === "create",
  });
  const [name, setName] = useState(
    action.kind === "create" ? "" : action.workspace.name,
  );
  const [language, setLanguage] = useState("");
  const selected = language || templates.data?.[0]?.language;
  const save = useMutation({
    mutationFn: async () => {
      if (action.kind !== "delete" && Array.from(name.trim()).length > 64)
        throw new Error("工作区名称不能超过 64 个字符。");
      if (action.kind === "create") {
        if (!selected) throw new Error("请先选择语言模板。");
        return request(
          api.POST("/api/workspaces", {
            body: { name: name.trim(), language: selected },
          }),
        );
      }
      const { id, revision, files, entry } = action.workspace;
      if (action.kind === "delete") {
        await request(api.DELETE("/api/workspaces/{id}", byID(id)));
      } else {
        return request(
          api.PUT("/api/workspaces/{id}", {
            ...byID(id),
            body: { name: name.trim(), revision, files, entry },
          }),
        );
      }
    },
    onSuccess: (workspace) => {
      cache.invalidateQueries({ queryKey: ["workspaces"] });
      if (action.kind !== "create")
        cache.removeQueries({ queryKey: ["workspace", action.workspace.id] });
      close();
      if (action.kind === "create" && workspace)
        navigate(`/workspaces/${workspace.id}`);
    },
  });
  const title = {
    create: "新建工作区",
    rename: "重命名工作区",
    delete: "删除工作区",
  }[action.kind];
  return (
    <Dialog
      title={title}
      close={() => {
        if (!save.isPending) close();
      }}
    >
      <form
        className="grid gap-5"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        {action.kind === "delete" ? (
          <p className="text-sm/6 break-all">
            确认删除「{name}」？工作区中的文件将无法恢复。
          </p>
        ) : (
          <label>
            工作区名称
            <input
              className="field mt-2"
              placeholder="例如 数据分析练习"
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </label>
        )}
        {action.kind === "create" && (
          <fieldset>
            <legend className="mb-2 text-sm font-medium">语言模板</legend>
            {templates.isPending && <Loading />}
            <Notice error={templates.error} retry={templates.refetch} />
            {templates.data?.length === 0 && (
              <Notice error="当前没有可用模板，请联系管理员。" />
            )}
            <div className="grid grid-cols-2 gap-3">
              {templates.data?.map((item) => (
                <label key={item.language} className="template">
                  <input
                    type="radio"
                    name="language"
                    value={item.language}
                    checked={selected === item.language}
                    onChange={() => setLanguage(item.language)}
                  />
                  <Language language={item.language} />
                  <small>{item.version}</small>
                </label>
              ))}
            </div>
          </fieldset>
        )}
        <Notice error={save.error} />
        <div className="flex justify-end gap-2">
          <Button variant="outline" disabled={save.isPending} onClick={close}>
            取消
          </Button>
          <Button
            type="submit"
            disabled={
              save.isPending ||
              !name.trim() ||
              (action.kind === "create" && !selected)
            }
            variant={action.kind === "delete" ? "destructive" : "default"}
          >
            {save.isPending
              ? "处理中…"
              : { create: "创建并打开", rename: "保存", delete: "确认删除" }[
                  action.kind
                ]}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}

export default function Workspaces() {
  const user = useOutletContext<User>();
  const [action, setAction] = useState<Action>();
  const [search, setSearch] = useState("");
  const query = useQuery({
    queryKey: ["workspaces"],
    queryFn: () => request(api.GET("/api/workspaces")),
    refetchInterval: (query) =>
      query.state.data?.some((item) => active(item.lastStatus || ""))
        ? 4000
        : false,
  });
  const filtered = query.data?.filter((item) =>
    item.name.toLowerCase().includes(search.toLowerCase().trim()),
  );
  return (
    <>
      <header className="app-top">
        <div className="frame">
          <Brand />
          <Account user={user} />
        </div>
      </header>
      <main className="frame workspaces">
        <div className="workspace-bar">
          <h1>我的工作区</h1>
          {!!query.data?.length && (
            <div className="input-icon">
              <Search />
              <input
                className="field"
                type="search"
                placeholder="搜索工作区"
                aria-label="搜索工作区"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </div>
          )}
          <Button onClick={() => setAction({ kind: "create" })}>
            <Plus />
            新建工作区
          </Button>
        </div>
        <Notice error={query.error} retry={query.refetch} />
        {query.isPending && <Loading />}
        {filtered && (
          <section className="workspace-table">
            {filtered.length === 0 ? (
              search ? (
                <div className="empty">
                  <FolderOpen />
                  <h2>没有匹配的工作区</h2>
                  <Button variant="outline" onClick={() => setSearch("")}>
                    清空搜索
                  </Button>
                </div>
              ) : (
                <div className="empty">
                  <img src="/sandbox.svg" alt="" />
                  <h2>创建第一个工作区</h2>
                  <p>从 Python 或 Node.js 模板开始，保存文件并查看运行记录。</p>
                  <Button
                    variant="outline"
                    onClick={() => setAction({ kind: "create" })}
                  >
                    选择模板
                    <ArrowRight />
                  </Button>
                </div>
              )
            ) : (
              <>
                <div className="workspace-row column-headings">
                  <span>名称</span>
                  <span>语言</span>
                  <span>最近运行</span>
                  <span>更新时间</span>
                  <span>操作</span>
                </div>
                {filtered.map((workspace) => (
                  <div className="workspace-row" key={workspace.id}>
                    <Link
                      className="ws-name"
                      to={`/workspaces/${workspace.id}`}
                      title={workspace.name}
                    >
                      <FolderOpen size={19} />
                      <span className="truncate">{workspace.name}</span>
                    </Link>
                    <Language language={workspace.language} />
                    <Status status={workspace.lastStatus} />
                    <time className="text-[13px] text-muted">
                      {displayDate(workspace.updatedAt)}
                    </time>
                    <div className="actions">
                      <Button
                        variant="ghost"
                        size="icon"
                        title="重命名"
                        aria-label={`重命名 ${workspace.name}`}
                        onClick={() => setAction({ kind: "rename", workspace })}
                      >
                        <Pencil />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        title="删除"
                        className="hover:text-rose-600"
                        aria-label={`删除 ${workspace.name}`}
                        onClick={() => setAction({ kind: "delete", workspace })}
                      >
                        <Trash2 />
                      </Button>
                    </div>
                  </div>
                ))}
              </>
            )}
          </section>
        )}
        {action && (
          <WorkspaceDialog action={action} close={() => setAction(undefined)} />
        )}
      </main>
    </>
  );
}
