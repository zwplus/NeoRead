// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { defaultDAV } from "../../../packages/neoread-core/src/webdav";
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
    await click("测试连接");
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
