export type WebDAVDraft = {
  address: string;
  directory: string;
  account: string;
  password: string;
  auto: boolean;
  results?: boolean;
};
export type WebDAVAction =
  "state" | "save" | "test" | "sync" | "clear" | "history" | "versions";
export type WebDAVState = Pick<
  WebDAVDraft,
  "address" | "directory" | "auto" | "results"
> & {
  configured: boolean;
  busy: boolean;
  revision: number;
  message: string;
  error: string;
  updated: number;
  history?: {
    record: string;
    created: string;
    local: string;
    remote: string;
  }[];
};
export type WebDAVRequest = (
  action: WebDAVAction,
  draft?: WebDAVDraft,
) => Promise<WebDAVState>;
export const defaultDAV = {
  address: "https://dav.jianguoyun.com/dav/",
  directory: "NeoRead",
  auto: false,
  results: false,
};
