// SPDX-License-Identifier: AGPL-3.0-only
// Copyright The Muster Authors

import { z } from "zod";

import { FBR, FMM } from "./support";

type Channel = "mattermost" | "bridge";
const fakes = { mattermost: FMM, bridge: FBR };
const endpoints = { mattermost: "/api/v4/posts", bridge: "/v1/messages" };
const call = z.object({
  method: z.string(),
  path: z.string(),
  body: z.string(),
  status: z.number(),
});
export type EditorCall = z.infer<typeof call>;

// A fake can contain headers and bodies from other tests. Never put the
// response, a JSON parser error or a validator's input into a test report.
async function read<T>(response: Response, schema: z.ZodType<T>) {
  if (!response.ok) throw new Error("Editor fake returned HTTP " + response.status);
  try {
    return schema.parse(await response.json());
  } catch {
    throw new Error("Invalid editor fake response");
  }
}

export async function markedCreates(
  response: Response,
  channel: Channel,
  marker: string,
  root?: string,
) {
  const calls = await read(response, z.array(call));
  const endpoint = endpoints[channel];
  return calls.filter(({ method, path, body }) => {
    if (method !== "POST") return false;
    if (channel === "bridge")
      return (
        (path === endpoint && body.includes(marker)) ||
        (!!root && path === endpoint + "/" + root + "/thread-replies")
      );
    if (path !== endpoint || (!body.includes(marker) && !(root && body.includes(root))))
      return false;
    // Replies need not contain the Root message's custom text.
    let parent: string | undefined;
    try {
      parent = z.object({ root_id: z.string().optional() }).parse(JSON.parse(body)).root_id;
    } catch {
      throw new Error("Invalid Mattermost post");
    }
    return parent ? parent === root : body.includes(marker);
  });
}

export async function editorCreates(channel: Channel, marker: string, root?: string) {
  return markedCreates(await fetch(fakes[channel] + "/requests"), channel, marker, root);
}

export async function editorDeletes(channel: Channel, ids: string[]) {
  const calls = await read(await fetch(fakes[channel] + "/requests"), z.array(call));
  const paths = ids.map((id) => endpoints[channel] + "/" + id);
  return calls.filter(({ method, path }) => method === "DELETE" && paths.includes(path)).length;
}

const message = z.object({ id: z.string(), edits: z.array(z.unknown()).nullish() });
const post = message.extend({ root_id: z.string(), delete_at: z.number(), props: z.unknown() });
const bridge = message.extend({
  envelope: z.object({ body: z.string() }),
  deleted: z.boolean(),
  replies: z.array(message).nullable(),
});

export async function nativePosts(marker: string, root?: string) {
  const posts = await read(await fetch(FMM + "/posts"), z.array(post).nullable());
  return (posts ?? [])
    .filter((p) =>
      root
        ? p.root_id === root && !p.delete_at
        : !p.root_id && JSON.stringify(p.props).includes(marker),
    )
    .map(({ id, edits, delete_at }) => ({ id, edits, delete_at }));
}

export async function bridgeMessages(marker: string) {
  const posts = await read(await fetch(FBR + "/messages"), z.array(bridge).nullable());
  return (posts ?? [])
    .filter((p) => p.envelope.body.includes(marker))
    .map(({ id, edits, deleted, replies }) => ({ id, edits, deleted, replies: replies ?? [] }));
}
