import type { Document } from "@neoread/core";

// The full library stays flat for readers, citations and document updates.
// Project only the matching rows onto their owners, preserving sort order.
export function groupPapers(documents: Document[], matches: Document[]) {
  const byId = new Map(documents.map((d) => [d.id, d]));
  const children = new Map<string, Document[]>();
  for (const doc of documents) {
    if (!doc.supplementOf || !byId.has(doc.supplementOf)) continue;
    const list = children.get(doc.supplementOf) ?? [];
    list.push(doc);
    children.set(doc.supplementOf, list);
  }
  const roots = new Set<Document>();
  const hits = new Set<string>();
  for (const doc of matches) {
    const parent = doc.supplementOf && byId.get(doc.supplementOf);
    roots.add(parent || doc);
    if (parent) hits.add(doc.id);
  }
  return { visible: [...roots], children, hits };
}

export function paperGroupIds(id: string, documents: Document[]) {
  const focus = documents.find((d) => d.id === id);
  if (focus?.library !== "papers" || focus.type !== "pdf") return [];
  const root = focus.supplementOf || id;
  if (
    root !== id &&
    !documents.some(
      (d) => d.id === root && d.library === "papers" && d.type === "pdf",
    )
  )
    return [];
  return [
    root,
    ...documents
      .filter(
        (d) =>
          d.supplementOf === root && d.library === "papers" && d.type === "pdf",
      )
      .map((d) => d.id),
  ];
}
