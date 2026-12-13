import createClient from "openapi-fetch";
import type { paths } from "./generated";
export type { paths, components } from "./generated";

export const api = createClient<paths>({
  credentials: "same-origin",
  headers: { "X-Sandbox-Request": "1" },
});
