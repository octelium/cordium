import * as React from "react";
import { cloneResource, isSameContent, Resource } from "../pb";

export const useDraft = <T extends Resource>(data: T) => {
  const create = () => ({ seen: data, base: data, req: cloneResource(data) });
  const [draft, setDraft] = React.useState(create);

  let isStale = false;
  if (!isSameContent(draft.seen, data)) {
    if (isSameContent(draft.base, data)) {
      setDraft({ ...draft, seen: data });
    } else if (
      isSameContent(draft.base, draft.req) ||
      isSameContent(draft.req, data)
    ) {
      setDraft(create);
    } else {
      isStale = true;
    }
  }

  return {
    req: draft.req,
    setReq: (req: T) => setDraft((cur) => ({ ...cur, req })),
    reset: () => setDraft(create),
    onSaved: (response: T) =>
      setDraft((cur) => ({
        ...cur,
        base: response,
        req: cloneResource(response),
      })),
    isStale,
  };
};
