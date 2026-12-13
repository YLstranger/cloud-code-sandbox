import { useLayoutEffect, useRef } from "react";
import { editor } from "monaco-editor/editor";
import "monaco-editor/features/tokenization/register";
import "monaco-editor/features/bracketMatching/register";
import "monaco-editor/features/clipboard/register";
import "monaco-editor/features/comment/register";
import "monaco-editor/features/contextmenu/register";
import "monaco-editor/features/find/register";
import "monaco-editor/features/indentation/register";
import "monaco-editor/features/linesOperations/register";
import "monaco-editor/features/wordOperations/register";
import "monaco-editor/features/codicon/register";
import "monaco-editor/languages/definitions/python/register";
import "monaco-editor/languages/definitions/javascript/register";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";

self.MonacoEnvironment = { getWorker: () => new EditorWorker() };

type Props = {
  files: Record<string, string>;
  active: string;
  readOnly: boolean;
  change: (path: string, text: string) => void;
};

function language(path: string) {
  if (path.endsWith(".py")) return "python";
  if (/\.[cm]?js$/.test(path)) return "javascript";
  return "plaintext";
}

// Keep each model and its undo stack scoped to this workspace's mounted editor.
export default function Editor({ files, active, readOnly, change }: Props) {
  const node = useRef<HTMLDivElement>(null);
  const view = useRef<editor.IStandaloneCodeEditor | null>(null);
  const models = useRef(new Map<string, editor.ITextModel>());
  const positions = useRef(new Map<string, editor.ICodeEditorViewState>());
  const selected = useRef("");
  const onEdit = useRef(change);
  useLayoutEffect(() => {
    onEdit.current = change;
  });

  useLayoutEffect(() => {
    const buffers = models.current;
    const states = positions.current;
    const instance = editor.create(node.current!, {
      model: null,
      minimap: { enabled: false },
      automaticLayout: true,
      scrollBeyondLastLine: false,
      padding: { top: 16, bottom: 10 },
      fontFamily: "Cascadia Code, Menlo, Consolas, monospace",
      fontSize: 14,
      lineHeight: 23,
      lineNumbersMinChars: 3,
      renderLineHighlight: "line",
      glyphMargin: false,
      overviewRulerBorder: false,
      stickyScroll: { enabled: false },
      links: false,
      ariaLabel: "代码编辑器",
      tabSize: 4,
      insertSpaces: true,
    });
    view.current = instance;
    return () => {
      instance.dispose();
      buffers.forEach((model) => model.dispose());
      buffers.clear();
      states.clear();
      view.current = null;
    };
  }, []);

  useLayoutEffect(() => {
    const instance = view.current!;
    instance.updateOptions({ readOnly });
    let target = models.current.get(active);
    if (!target) {
      const model = editor.createModel(files[active], language(active));
      model.onDidChangeContent(() => onEdit.current(active, model.getValue()));
      target = model;
      models.current.set(active, target);
    }
    if (target !== instance.getModel()) {
      const previous = instance.saveViewState();
      if (previous) positions.current.set(selected.current, previous);
      instance.setModel(target);
      instance.restoreViewState(positions.current.get(active) || null);
      selected.current = active;
    }
    for (const [path, model] of models.current) {
      if (!Object.hasOwn(files, path)) {
        model.dispose();
        models.current.delete(path);
        positions.current.delete(path);
      }
    }
  }, [files, active, readOnly]);

  return <div ref={node} className="code-editor" />;
}
