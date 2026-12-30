import { createHash, randomUUID } from "node:crypto";
import { readFile, rename, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import {
  defaultDAV,
  type WebDAVAction,
  type WebDAVDraft,
  type WebDAVState,
} from "../../../packages/neoread-core/src/webdav";

type Config = WebDAVDraft & { device: string };
type Vault = Pick<
  Electron.SafeStorage,
  | "isEncryptionAvailable"
  | "getSelectedStorageBackend"
  | "encryptString"
  | "decryptString"
>;
type Endpoint = (
  payload: Config & { test: boolean; history: boolean; versions: boolean },
) => Promise<{
  sent: number;
  received: number;
  conflicts: number;
  error?: string;
  history?: WebDAVState["history"];
}>;

// One encrypted profile per local library. The renderer never gets back
// saved credentials, including the account. A changed destination requires
// fresh credentials even when invoked directly over IPC.
export class WebDAVService {
  private file: string;
  private busy = false;
  private revision = 0;
  private error = "";
  private message = "";
  private updated = 0;
  private timer?: ReturnType<typeof setTimeout>;
  private stopped = false;
  private settings: Config | undefined;
  constructor(
    userData: string,
    library: string,
    private vault: Vault,
    private call: Endpoint,
  ) {
    this.file = join(
      userData,
      "webdav-" + createHash("sha256").update(library).digest("hex") + ".bin",
    );
  }
  private secure() {
    return (
      this.vault.isEncryptionAvailable() &&
      (process.platform !== "linux" ||
        !["basic_text", "unknown"].includes(
          this.vault.getSelectedStorageBackend(),
        ))
    );
  }
  async start() {
    try {
      const data = await readFile(this.file);
      if (!this.secure()) throw new Error();
      this.settings = JSON.parse(this.vault.decryptString(data)) as Config;
      this.schedule(30000);
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT")
        this.error = "无法解密本机配置，请检查系统密钥环或重新配置。";
    }
  }
  stop() {
    this.stopped = true;
    clearTimeout(this.timer);
  }
  private schedule(delay = 600000) {
    clearTimeout(this.timer);
    if (!this.stopped && this.settings?.auto) {
      this.timer = setTimeout(() => {
        void this.run("sync");
      }, delay);
      this.timer.unref();
    }
  }
  private state(): WebDAVState {
    const { address, directory, auto } = this.settings ?? defaultDAV;
    return {
      address,
      directory,
      auto,
      results: this.settings?.results === true,
      configured: !!this.settings,
      busy: this.busy,
      revision: this.revision,
      error: this.error,
      message: this.message,
      updated: this.updated,
    };
  }
  private prepare(input: WebDAVDraft): Config | undefined {
    const address = input.address.trim(),
      directory = input.directory.trim();
    const old = this.settings;
    let url: URL;
    try {
      url = new URL(address);
    } catch {
      return;
    }
    if (
      url.protocol !== "https:" ||
      url.username ||
      url.password ||
      url.search ||
      url.hash ||
      !directory ||
      directory === "." ||
      directory === ".." ||
      /[\\/?#\x00-\x1f]/.test(directory) ||
      typeof input.auto !== "boolean"
    )
      return;
    const same = old && old.address === address && old.directory === directory;
    const account = input.account.trim() || (same ? old.account : "");
    const password =
      input.password || (same && old.account === account ? old.password : "");
    if (
      !account ||
      !password ||
      /[:\r\n]/.test(account) ||
      typeof password !== "string"
    )
      return;
    return {
      address,
      directory,
      account,
      password,
      auto: input.auto,
      results: input.results === true,
      device: same && account === old.account ? old.device : randomUUID(),
    };
  }
  async run(action: WebDAVAction, draft?: WebDAVDraft): Promise<WebDAVState> {
    if (action === "state" || this.busy || this.stopped) return this.state();
    this.busy = true;
    this.revision++;
    let history: WebDAVState["history"];
    try {
      this.error = "";
      this.message = "";
      if (action === "clear") {
        await rm(this.file, { force: true });
        this.settings = undefined;
        this.message = "本机配置已移除，云端文件保留。";
        this.updated = 0;
      } else if (
        action === "save" ||
        action === "test" ||
        action === "sync" ||
        action === "history" ||
        action === "versions"
      ) {
        const config =
          action === "test" || action === "save"
            ? draft && this.prepare(draft)
            : this.settings;
        if (!config)
          this.error =
            "请填写 HTTPS 地址、单层目录名、账号和应用密码。更换目标时请重新填写凭据。";
        else if (action === "save") {
          if (!this.secure()) this.error = "系统安全存储不可用，未保存凭据。";
          else {
            const temp = this.file + "." + randomUUID();
            try {
              await writeFile(
                temp,
                this.vault.encryptString(JSON.stringify(config)),
                { mode: 0o600, flag: "wx" },
              );
              await rename(temp, this.file);
            } finally {
              await rm(temp, { force: true });
            }
            if (this.settings?.device !== config.device) this.updated = 0;
            this.settings = config;
            this.message = "设置已安全保存";
          }
        } else {
          const r = await this.call({
            ...config,
            results: config.results === true,
            test: action === "test",
            history: action === "history",
            versions: action === "versions",
          });
          if (r.error) this.error = r.error;
          else if (action === "history" || action === "versions")
            history = r.history ?? [];
          else if (action === "test") this.message = "连接成功，目录可访问";
          else {
            this.updated = Date.now();
            this.message =
              "已发送 " +
              r.sent +
              " 条，接收 " +
              r.received +
              " 条，保留 " +
              r.conflicts +
              " 组冲突。";
          }
        }
      }
    } catch {
      this.error =
        action === "save" || action === "clear"
          ? "本机安全存储操作失败，请检查系统密钥环和磁盘。"
          : "本地同步服务未响应，请稍后重试。";
    } finally {
      this.busy = false;
      this.schedule();
    }
    const result = { ...this.state(), history };
    // A probe describes an unsaved draft, never a newly opened settings panel.
    if (action === "test") {
      this.message = "";
      this.error = "";
    }
    return result;
  }
}
