import { useRef, useState, useLayoutEffect } from "react";
import { RotateCcw, Terminal, Maximize2, Minimize2 } from "lucide-react";
import { Button } from "./components/ui/button";
import { Loading, Notice, Status } from "./common";
import {
  active,
  byteLength,
  displayDate,
  duration,
  languageLabel,
  reasonLabel,
  type Run,
} from "./model";
import { useEvents } from "./events";

function Snapshot({ run }: { run: Run }) {
  const { snapshot } = run;
  const [file, select] = useState(snapshot?.entry || "");
  if (!snapshot) return <Notice error="此运行的快照不可用。" />;
  return (
    <div className="snapshot">
      <div className="flex flex-wrap items-center gap-3 text-xs text-muted">
        <label>
          只读快照 · r{snapshot.revision}
          <select
            aria-label="查看快照文件"
            className="ml-3 rounded border border-line px-2 py-1 font-mono"
            value={file}
            onChange={(event) => select(event.target.value)}
          >
            {Object.keys(snapshot.files).map((name) => (
              <option key={name}>{name}</option>
            ))}
          </select>
        </label>
        入口 {snapshot.entry}
      </div>
      <pre data-testid="snapshot">{snapshot.files[file]}</pre>
      <p className="text-xs text-muted">当次标准输入</p>
      <pre>{snapshot.stdin || "（空）"}</pre>
    </div>
  );
}

function Metadata({ run, seq }: { run: Run; seq: number }) {
  const template = run.snapshot?.template;
  const data = [
    ["运行 ID", run.id],
    ["创建时间", displayDate(run.createdAt)],
    ["开始时间", displayDate(run.startedAt)],
    ["结束时间", displayDate(run.finishedAt)],
    ["耗时", duration(run)],
    ["退出码", run.exitCode ?? "—"],
    ["结束原因", reasonLabel(run.reason)],
    ["事件序号", `已接收 ${seq}，服务端记录至 ${run.lastSeq}`],
    [
      "沙箱回收",
      run.status === "queued" ? "尚未分配" : run.cleaned ? "已完成" : "待确认",
    ],
    ...(run.retryOfRunId ? [["重跑来源", run.retryOfRunId]] : []),
    ...(template
      ? [
          ["模板", `${languageLabel(template.language)} · ${template.version}`],
          ["镜像", template.image],
          [
            "运行限制",
            `${template.limits.seconds} 秒 · ${template.limits.cpus} CPU · ${template.limits.memoryMiB} MiB 内存 · ${template.limits.diskMiB} MiB 临时空间 · ${template.limits.pids} 个进程/线程 · 输出 ${template.limits.outputBytes / 1024} KiB`,
          ],
          ["网络", template.network === "none" ? "禁用" : template.network],
        ]
      : []),
  ];
  return (
    <dl className="run-info">
      {data.map(([key, value]) => (
        <div key={key}>
          <dt>{key}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
}

const labels = {
  stdout: "标准输出",
  stderr: "标准错误",
  stdin: "标准输入",
  info: "运行信息",
  snapshot: "代码快照",
};
export type Tab = keyof typeof labels;

interface PanelProps {
  tab: Tab;
  onTab: (tab: Tab) => void;
  stdin: string;
  changeInput: (text: string) => void;
  run?: Run;
  loading: boolean;
  error?: Error | null;
  busy: boolean;
  retry: () => void;
  expanded: boolean;
  expand: () => void;
}

function Stream({ run, tab, onTab, retry, busy }: PanelProps & { run: Run }) {
  const log = useEvents(run);
  const output = useRef<HTMLPreElement>(null);
  const follow = useRef(true);
  useLayoutEffect(() => {
    if (output.current && follow.current)
      output.current.scrollTop = output.current.scrollHeight;
  }, [tab, log.seq]);
  return (
    <>
      <div className="run-summary">
        <Status status={run.status} cancelling={run.cancelRequested} />
        <span>{displayDate(run.createdAt)}</span>
        {run.snapshot && <span>r{run.snapshot.revision}</span>}
        {run.exitCode != null && <span>退出码 {run.exitCode}</span>}
        {run.finishedAt && run.startedAt && <span>{duration(run)}</span>}
        {run.reason && run.status !== "succeeded" && (
          <span>{reasonLabel(run.reason)}</span>
        )}
        {log.stderr && tab === "stdout" && (
          <button
            className="text-rose-700 underline"
            onClick={() => onTab("stderr")}
          >
            查看标准错误
          </button>
        )}
        {log.reconnecting && <span role="status">日志重连中…</span>}
        {!active(run.status) && (
          <Button
            variant="outline"
            size="sm"
            className="ml-auto"
            disabled={!run.snapshot || busy}
            onClick={retry}
          >
            <RotateCcw />
            按旧快照重跑
          </Button>
        )}
      </div>
      {run.truncated && <Notice error="输出已达到限制，后续内容已截断。" />}
      {run.outputIncomplete && (
        <Notice error="部分输出未能恢复，以下内容可能不完整。" />
      )}
      {log.missing && <Notice error="尚有日志缺口，正在尝试补齐。" />}
      {tab === "snapshot" ? (
        <Snapshot run={run} />
      ) : tab === "info" ? (
        <Metadata run={run} seq={log.seq} />
      ) : (
        tab !== "stdin" && (
          <pre
            ref={output}
            className={`output ${tab}`}
            data-testid={tab}
            onScroll={(e) => {
              const el = e.currentTarget;
              follow.current =
                el.scrollHeight - el.clientHeight - el.scrollTop < 30;
            }}
          >
            {log[tab] || (
              <span className="text-muted">
                {run.status === "queued"
                  ? "等待执行节点领取。节点离线或名额已满时，任务会留在队列中。"
                  : active(run.status)
                    ? "等待程序输出…"
                    : log.seq < run.lastSeq
                      ? "正在恢复日志…"
                      : "没有可显示的内容"}
              </span>
            )}
          </pre>
        )
      )}
    </>
  );
}

export default function Console(props: PanelProps) {
  const {
    run,
    tab,
    stdin,
    changeInput,
    onTab,
    error,
    loading,
    expanded,
    expand,
    busy,
  } = props;
  return (
    <section className="console" aria-label="运行面板">
      <div className="panel-tabs">
        <Terminal size={17} className="mx-3 shrink-0 text-muted" />
        {(Object.keys(labels) as Tab[]).map((key) => (
          <button
            key={key}
            onClick={() => onTab(key)}
            aria-pressed={tab === key}
          >
            {labels[key]}
            {key === "stdin" && !!stdin && <span className="dot" />}
          </button>
        ))}
        <Button
          variant="ghost"
          size="icon"
          className="ml-auto"
          onClick={expand}
          aria-label={expanded ? "还原面板" : "放大面板"}
        >
          {expanded ? <Minimize2 /> : <Maximize2 />}
        </Button>
      </div>
      {tab === "stdin" && (
        <div className="stdin">
          <label htmlFor="stdin">
            仅用于下一次运行当前代码 · {byteLength(stdin)} / 65536 字节
          </label>
          <textarea
            id="stdin"
            spellCheck={false}
            disabled={busy}
            value={stdin}
            onChange={(e) => changeInput(e.target.value)}
            placeholder="运行前写入标准输入，支持多行。提交成功后自动清空。"
          />
        </div>
      )}
      <div hidden={tab === "stdin"} className="run-panel">
        <Notice error={error} />
        {loading ? (
          <Loading>读取运行记录…</Loading>
        ) : run ? (
          <Stream key={run.id} {...props} run={run} />
        ) : (
          !error && (
            <p className="p-5 text-[13px] text-muted">
              还没有运行记录。运行当前代码后，在这里查看结果。
            </p>
          )
        )}
      </div>
    </section>
  );
}
