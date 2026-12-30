import { expect, it } from "vitest";
import { paper } from "./fixtures";
import { groupPapers, paperGroupIds } from "./supplements";
import { duplicateGroups } from "./model";

it("keeps the same scope from either PDF, ignoring ordinary links and unrelated documents", () => {
  const main = paper({ id: "a", related: ["d"] });
  const child = paper({ id: "b", supplementOf: "a" });
  const docs = [
    child,
    main,
    paper({ id: "c", supplementOf: "a" }),
    paper({ id: "d", title: "Other" }),
  ];
  for (const id of ["a", "b", "c"])
    expect(paperGroupIds(id, docs)).toEqual(["a", "b", "c"]);
  expect(groupPapers(docs, [child]).visible).toEqual([main]);
  expect(duplicateGroups(docs)).toEqual([]);
  expect(groupPapers([child], [child]).visible).toEqual([child]);
});
