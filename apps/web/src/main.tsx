import { StrictMode, lazy, Suspense, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  createBrowserRouter,
  RouterProvider,
  Outlet,
  useNavigate,
} from "react-router-dom";
import {
  QueryClient,
  QueryClientProvider,
  useQuery,
  useMutation,
  useQueryClient,
} from "@tanstack/react-query";
import { ArrowRight, Eye, EyeOff, LockKeyhole, UserRound } from "lucide-react";
import { api } from "@sandbox/api-client";
import { Button } from "./components/ui/button";
import { Brand, Loading, Notice } from "./common";
import { ApiError, currentUser, request } from "./model";
import Workspaces from "./workspaces";
import "./index.css";

const Studio = lazy(() => import("./studio"));
const client = new QueryClient({
  defaultOptions: { queries: { retry: false, refetchOnWindowFocus: false } },
});

function Login() {
  const [visible, setVisible] = useState(false);
  const cache = useQueryClient();
  const navigate = useNavigate();
  const login = useMutation({
    mutationFn: (body: { username: string; password: string }) =>
      request(api.POST("/api/login", { body })),
    onSuccess: (user) => {
      cache.setQueryData(["me"], user);
      navigate("/", { replace: true });
    },
  });

  return (
    <main className="login">
      <aside className="cover">
        <Brand />
        <img className="cover-art" src="/sandbox.svg" alt="" />
        <div className="cover-caption">
          <h2>云端代码沙箱</h2>
          <p>在浏览器中编写代码，在隔离环境中运行。</p>
        </div>
      </aside>
      <section>
        <form
          className="credentials"
          onSubmit={(event) => {
            event.preventDefault();
            const form = new FormData(event.currentTarget);
            login.mutate({
              username: String(form.get("username")).trim(),
              password: String(form.get("password")),
            });
          }}
        >
          <h1>登录云栈</h1>
          <p className="mb-9 text-sm text-muted">
            使用管理员分配的账号进入工作区。
          </p>
          <label htmlFor="username">用户名</label>
          <div className="input-icon">
            <UserRound />
            <input
              className="field"
              id="username"
              name="username"
              autoComplete="username"
              placeholder="输入用户名"
              required
            />
          </div>
          <label htmlFor="password">密码</label>
          <div className="input-icon">
            <LockKeyhole />
            <input
              className="field"
              id="password"
              name="password"
              type={visible ? "text" : "password"}
              autoComplete="current-password"
              placeholder="输入密码"
              required
            />
            <Button
              variant="ghost"
              size="icon"
              aria-label={visible ? "隐藏密码" : "显示密码"}
              onClick={() => setVisible(!visible)}
            >
              {visible ? <EyeOff /> : <Eye />}
            </Button>
          </div>
          <Notice
            error={
              login.error instanceof ApiError && login.error.status === 401
                ? "用户名或密码不正确。"
                : login.error
            }
          />
          <Button
            className="mt-3 h-12 w-full text-[15px]"
            type="submit"
            disabled={login.isPending}
          >
            {login.isPending ? "登录中…" : "登录"}
            <ArrowRight />
          </Button>
        </form>
      </section>
    </main>
  );
}

function App() {
  const me = useQuery({
    queryKey: ["me"],
    queryFn: currentUser,
    staleTime: Infinity,
  });
  useEffect(() => {
    function expire() {
      if (!client.getQueryData(["me"])) return;
      client.setQueryData(["me"], null);
      client.removeQueries({
        predicate: (query) => query.queryKey[0] !== "me",
      });
      client.getMutationCache().clear();
    }
    window.addEventListener("session-expired", expire);
    return () => window.removeEventListener("session-expired", expire);
  }, []);
  if (me.isPending) return <Loading />;
  if (me.error) return <Notice error={me.error} retry={me.refetch} />;
  if (!me.data) return <Login />;
  return (
    <Suspense fallback={<Loading />}>
      <Outlet context={me.data} />
    </Suspense>
  );
}

const router = createBrowserRouter([
  {
    element: <App />,
    children: [
      { path: "/", element: <Workspaces /> },
      { path: "/workspaces/:id", element: <Studio /> },
      {
        path: "*",
        element: (
          <a className="m-10 block" href="/">
            页面不存在，返回工作区
          </a>
        ),
      },
    ],
  },
]);
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
