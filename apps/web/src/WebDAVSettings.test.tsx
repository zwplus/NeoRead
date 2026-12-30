// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import {
  defaultDAV,
  type WebDAVRequest,
  type WebDAVState,
} from "../../../packages/neoread-core/src/webdav";
import { WebDAVSettings } from "./WebDAVSettings";
vi.mock("./store", () => ({ refreshLibrary: vi.fn(), refreshTrash: vi.fn() }));
it("shows the default address and masks credentials, saves before sync and renders errors and conflict content as text", async () => {
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  const original = window.neoreadDesktop;
  const initial = {
    ...defaultDAV,
    configured: false,
    busy: false,
    error: "",
    message: "",
    updated: 0,
    revision: 0,
  };
  const invoke = vi.fn(async (action: string) => ({
    ...initial,
    configured: action !== "state",
    error: action === "test" ? "连接失败" : "",
    history:
      action === "history"
        ? [
            {
              created: "today",
              record: "abc/note",
              local: '"text"',
              remote: '"<img src=x>"',
            },
          ]
        : undefined,
  }));
  window.neoreadDesktop = { ...original, webdav: invoke } as NonNullable<
    Window["neoreadDesktop"]
  >;
  const button = (text: string) =>
    Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === text,
    )!;
  const click = async (text: string) => {
    await act(async () => {
      button(text).click();
    });
  };
  try {
    await act(async () => {
      root.render(<WebDAVSettings open />);
    });
    expect(host.querySelector("input")?.value).toBe(defaultDAV.address);
    expect(host.querySelectorAll("input[type=password]")).toHaveLength(2);
    expect(button("立即同步").disabled).toBe(true);
    expect(
      host.querySelector("[role=switch]")?.getAttribute("aria-checked"),
    ).toBe("false");
    const results = host.querySelector<HTMLButtonElement>(
      '[aria-label="同步译文与解析结果"]',
    )!;
    expect(results.getAttribute("aria-checked")).toBe("false");
    // Base UI re-dispatches switch clicks as PointerEvents, absent in jsdom.
    vi.stubGlobal("PointerEvent", MouseEvent);
    try {
      await act(async () => results.click());
    } finally {
      vi.unstubAllGlobals();
    }
    expect(results.getAttribute("aria-checked")).toBe("true");
    await click("测试连接");
    expect(invoke).toHaveBeenCalledWith(
      "test",
      expect.objectContaining({ results: true }),
    );
    expect(host.querySelector("[role=alert]")?.textContent).toBe("连接失败");
    await click("保存设置");
    expect(button("立即同步").disabled).toBe(false);
    await click("立即同步");
    expect(invoke).toHaveBeenCalledWith("sync", undefined);
    await click("查看冲突");
    expect(host.textContent).toContain("<img src=x>");
    expect(host.querySelector("img")).toBeNull();
  } finally {
    await act(async () => root.unmount());
    host.remove();
    window.neoreadDesktop = original;
  }
});

it.each([true, false])(
  "replaces the previous connection result after an edit (first success: %s)",
  async (firstSuccess) => {
    vi.useFakeTimers();
    const initial = {
      ...defaultDAV,
      configured: true,
      busy: false,
      updated: 1234,
      error: "",
      message: "",
      revision: 0,
    };
    const success = "连接成功，目录可访问";
    const failure = "拒绝访问";
    const response = (ok: boolean, revision: number) => ({
      ...initial,
      revision,
      // Even an older desktop might include stale success text with a failure.
      message: success,
      error: ok ? "" : failure,
    });
    const first = response(firstSuccess, 1);
    const second = response(!firstSuccess, 2);
    let finishPoll!: (state: WebDAVState) => void;
    let finishTest!: (state: WebDAVState) => void;
    const invoke = vi
      .fn<WebDAVRequest>()
      .mockResolvedValueOnce(initial)
      .mockResolvedValueOnce(first)
      .mockResolvedValueOnce(first)
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishPoll = resolve;
          }),
      )
      .mockImplementationOnce(
        () =>
          new Promise((resolve) => {
            finishTest = resolve;
          }),
      )
      .mockResolvedValue({ ...initial, revision: 2 });
    const original = window.neoreadDesktop;
    window.neoreadDesktop = { ...original, webdav: invoke } as NonNullable<
      Window["neoreadDesktop"]
    >;
    const host = document.createElement("div");
    const root = createRoot(host);
    const click = () =>
      act(async () => {
        Array.from(host.querySelectorAll("button"))
          .find((b) => b.textContent === "测试连接")!
          .click();
      });
    const poll = () =>
      act(async () => {
        await vi.advanceTimersByTimeAsync(15000);
      });
    const check = (ok?: boolean) => {
      expect(host.textContent!.includes(success)).toBe(ok === true);
      expect(host.querySelector("[role=alert]")?.textContent).toBe(
        ok === false ? failure : undefined,
      );
      expect(host.textContent).toContain("最近同步");
    };
    try {
      await act(async () => root.render(<WebDAVSettings open />));
      await click();
      check(firstSuccess);
      const password = host.querySelectorAll("input[type=password]")[1];
      await act(async () => {
        Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        )!.set!.call(password, firstSuccess ? "wrong" : "correct");
        password.dispatchEvent(new Event("input", { bubbles: true }));
      });
      check();
      await poll();
      check();
      await poll();
      await click();
      expect(host.textContent).toContain("正在测试连接");
      check();
      await act(async () => finishTest(second));
      check(!firstSuccess);
      await act(async () => finishPoll(first));
      check(!firstSuccess);
      await poll();
      check(!firstSuccess);
      invoke.mockResolvedValueOnce({
        ...initial,
        revision: 3,
        updated: 2345,
        message: "已发送 1 条",
      });
      await poll();
      check();
      expect(host.textContent).toContain("已发送 1 条");
    } finally {
      await act(async () => root.unmount());
      window.neoreadDesktop = original;
      vi.useRealTimers();
    }
  },
);
