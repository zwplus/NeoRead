import { useEffect, useState, useRef } from "react";
import { Button } from "@neoread/ui/components/button";
import { Input } from "@neoread/ui/components/input";
import { Switch } from "@neoread/ui/components/switch";
import {
  defaultDAV,
  type WebDAVDraft,
  type WebDAVState,
  type WebDAVAction,
} from "../../../packages/neoread-core/src/webdav";
import { refreshLibrary, refreshTrash } from "./store";
import { t } from "./i18n";

function display(raw: string) {
  if (!raw) return t("已删除");
  try {
    const value = JSON.parse(raw);
    return typeof value === "string" ? value : JSON.stringify(value, null, 2);
  } catch {
    return raw;
  }
}

export function WebDAVSettings({ open }: { open: boolean }) {
  const invoke = window.neoreadDesktop?.webdav;
  const [state, setState] = useState<WebDAVState>();
  const [draft, setDraft] = useState<WebDAVDraft>({
    ...defaultDAV,
    account: "",
    password: "",
  });
  const [pending, setPending] = useState<WebDAVAction>();
  const [error, setError] = useState("");
  const [versions, setVersions] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);
  const epoch = useRef(0);
  useEffect(() => {
    let closed = false;
    setDraft({ ...defaultDAV, account: "", password: "" });
    setState(undefined);
    setPending(undefined);
    setError("");
    setConfirmClear(false);
    if (!open || !invoke) return;
    let timer: ReturnType<typeof setTimeout>;
    let initial = true;
    const poll = async () => {
      const revision = epoch.current;
      let delay = 15000;
      try {
        const next = await invoke("state");
        if (next.busy) delay = 2500;
        if (revision !== epoch.current) return;
        setError("");
        setState((previous) => {
          // Repeated polls must not restore dismissed feedback or erase a draft's test result.
          if (
            previous &&
            (next.revision < previous.revision ||
              (next.revision === previous.revision && !previous.busy))
          )
            return previous;
          return { ...next, history: previous?.history };
        });
        if (initial) {
          initial = false;
          setDraft({
            address: next.address,
            directory: next.directory,
            auto: next.auto,
            results: next.results === true,
            account: "",
            password: "",
          });
        }
      } catch {
        if (revision === epoch.current) setError(t("本地同步服务不可用"));
      } finally {
        if (!closed) timer = setTimeout(() => void poll(), delay);
      }
    };
    void poll();
    return () => {
      closed = true;
      epoch.current++;
      clearTimeout(timer);
    };
  }, [open, invoke]);
  if (!invoke || !open) return null;
  const busy = !!pending || !!state?.busy;
  const alert = busy ? "" : error || state?.error;
  const dirty =
    !state?.configured ||
    draft.address !== state.address ||
    draft.directory !== state.directory ||
    draft.auto !== state.auto ||
    !!draft.results !== !!state.results ||
    !!draft.account ||
    !!draft.password;
  const clearFeedback = () => {
    epoch.current++;
    setError("");
    setConfirmClear(false);
    setState((previous) => previous && { ...previous, error: "", message: "" });
  };
  const edit = (change: Partial<WebDAVDraft>) => {
    clearFeedback();
    setDraft({ ...draft, ...change });
  };
  const run = async (action: WebDAVAction) => {
    clearFeedback();
    const revision = epoch.current;
    setPending(action);
    setVersions(action === "versions");
    try {
      const next = await invoke(
        action,
        action === "test" || action === "save" ? draft : undefined,
      );
      if (action === "sync" && next.updated)
        void Promise.all([refreshLibrary(), refreshTrash()]).catch(() => {});
      if (revision !== epoch.current) return;
      setError("");
      setState(next);
      if (
        !next.error &&
        !next.busy &&
        (action === "save" || action === "clear")
      ) {
        setDraft({
          address: next.address,
          directory: next.directory,
          auto: next.auto,
          results: next.results === true,
          account: "",
          password: "",
        });
      }
    } catch {
      if (revision === epoch.current) setError(t("本地同步服务不可用"));
    } finally {
      if (revision === epoch.current) {
        epoch.current++;
        setPending(undefined);
      }
    }
  };
  const field = (
    key: "address" | "directory" | "account" | "password",
    label: string,
  ) => {
    const secret = key === "password" || key === "account";
    return (
      <label className="grid min-w-0 gap-1.5 text-xs">
        {label}
        <Input
          disabled={busy || !state}
          type={secret ? "password" : "text"}
          autoComplete={secret ? "new-password" : "off"}
          spellCheck={false}
          placeholder={
            secret && state?.configured ? t("已保存，留空沿用") : undefined
          }
          value={draft[key]}
          onChange={(e) => edit({ [key]: e.target.value })}
        />
      </label>
    );
  };
  return (
    <section data-settings-block id="settings-webdav" className="grid gap-4">
      <h3 className="text-sm font-medium">{t("坚果云 / WebDAV 同步")}</h3>
      <p className="text-muted-foreground text-xs leading-5">
        {t(
          "将书籍、论文、附件、阅读进度和笔记批注同步到自己的服务器。请使用独立目录和应用密码。云端文件未额外加密。",
        )}
      </p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="sm:col-span-2">
          {field("address", t("WebDAV 地址"))}
        </div>
        {field("account", t("账号"))}
        {field("password", t("应用密码"))}
        {field("directory", t("独立目录"))}
        <label className="flex items-center justify-between gap-2 text-sm">
          {t("自动同步（每 10 分钟）")}
          <Switch
            aria-label={t("自动同步")}
            disabled={busy || !state}
            checked={draft.auto}
            onCheckedChange={(auto) => edit({ auto })}
          />
        </label>
        <label className="flex items-center justify-between gap-3 text-sm sm:col-span-2">
          <span>
            {t("同步译文与解析结果")}
            <span className="text-muted-foreground block text-xs leading-5">
              {t(
                "可选。包含已完成的译文、版面、OCR 和关联图片，可能显著增加云空间和流量。请在需要的设备上分别启用并保存。",
              )}
            </span>
          </span>
          <Switch
            aria-label={t("同步译文与解析结果")}
            disabled={busy || !state}
            checked={draft.results === true}
            onCheckedChange={(results) => edit({ results })}
          />
        </label>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          variant="outline"
          disabled={busy || !state}
          onClick={() => void run("test")}
        >
          {t("测试连接")}
        </Button>
        <Button
          size="sm"
          variant="outline"
          disabled={busy || !dirty || !state}
          onClick={() => void run("save")}
        >
          {t("保存设置")}
        </Button>
        <Button
          size="sm"
          disabled={busy || dirty}
          onClick={() => void run("sync")}
        >
          {t("立即同步")}
        </Button>
        {state?.configured && (
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() => void run("history")}
          >
            {t("查看冲突")}
          </Button>
        )}
        {state?.configured && state.results && (
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() => void run("versions")}
          >
            {t("查看译文版本")}
          </Button>
        )}
        {(state?.configured || state?.error) && (
          <Button
            size="sm"
            variant="ghost"
            disabled={busy}
            onClick={() =>
              confirmClear ? void run("clear") : setConfirmClear(true)
            }
          >
            {confirmClear ? t("确认移除本机配置") : t("移除配置")}
          </Button>
        )}
      </div>
      <div role="status" className="text-muted-foreground text-xs leading-5">
        {busy
          ? pending === "test"
            ? t("正在测试连接…")
            : t("正在处理，请稍候…")
          : alert
            ? null
            : state?.message ||
              t("默认关闭。测试连接后保存设置，再点立即同步。")}
        {state?.updated ? (
          <div>
            {t("最近同步")} {new Date(state.updated).toLocaleString()} ·{" "}
            {t("已打开的文档请关闭后重开。")}
          </div>
        ) : null}
      </div>
      {alert && (
        <p role="alert" className="text-destructive text-xs">
          {alert}
        </p>
      )}
      {state?.history && (
        <div className="grid max-h-64 gap-2 overflow-auto text-xs">
          <p>
            {versions
              ? t(
                  "最近 100 条同步译文，按文档、块、语言和解析版本区分，可复制内容。",
                )
              : state.history.length
                ? t("最近 100 组冲突，可复制需要的内容后手动恢复。")
                : t("暂无冲突记录")}
          </p>
          {state.history.map((c, i) => (
            <details key={i} className="min-w-0 break-all">
              <summary className="cursor-pointer">
                {c.created} · {c.record}
              </summary>
              {(
                [
                  [versions ? "原文" : "本机", c.local],
                  [versions ? "译文" : "远端", c.remote],
                ] as const
              ).map(([title, value]) => (
                <div key={title} className="bg-muted mt-2 rounded p-2">
                  <strong>{t(title)}</strong>
                  <pre className="mt-1 select-text whitespace-pre-wrap">
                    {display(value)}
                  </pre>
                </div>
              ))}
            </details>
          ))}
        </div>
      )}
    </section>
  );
}
