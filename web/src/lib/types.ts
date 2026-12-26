export type Me = {
  id: string;
  name: string;
  email: string;
  workspace_id: string;
  workspace_name: string;
  workspace_type: 'personal' | 'team';
  is_admin: boolean;
  /** The team's owner: the person who created it. */
  is_root?: boolean;
  /** An administrator of the deployment (/admin), not just of this workspace. */
  administers: boolean;
};

/** A role a team shows: the owner who created it, its admins and its members. */
export type Role = 'owner' | 'admin' | 'member';

export type Member = { member_id: string; user_id: string; name: string; email: string; role: Role; joined_at: string };

/** An invitation as the team's admins see it. */
export type Invitation = { id: string; email: string; role: Role; created_at: string; expires_at: string };

/** An invitation as the invited person sees it. */
export type Offer = { id: string; workspace_id: string; workspace: string; role: Role; invited_by: string; expires_at: string };

export type Workspace = { id: string; name: string; slug: string; type: 'personal' | 'team' };

export type Conversation = {
  id: string;
  title: string;
  pinned: boolean;
  created_at: string;
  updated_at: string;
  archived?: boolean;
  /** A temporary conversation: unlisted, deleted after this. */
  expires_at?: string;
  messages?: Message[];
};

export type Attachment = { id: string; name: string; mime: string; size: number };

export type Message = {
  id: string;
  parent_id: string | null;
  role: 'user' | 'assistant';
  content: string;
  tools: string[];
  degraded?: boolean;
  created_at: string;
  /** The "provider:model" that wrote an answer. */
  model?: string;
  /** A question's attachments; bytes at /conversations/{id}/files/{file}. */
  files?: Attachment[];
  /** The person's thumbs on an answer: 1 up, -1 down, absent unrated. */
  rating?: number;
  /** Interfaces a connector returned with an answer (MCP-UI), drawn in the artifact frame. */
  widgets?: Widget[];
};

/** A connector's interface: HTML for the person, never read by the model. */
type Widget = { connector: string; uri: string; html: string };

/** The parent_id of a question that starts a new tree beside the first. */
export const ROOT = '00000000-0000-0000-0000-000000000000';

/** A scope as the authorization server describes it to a person. */
export type Scope = { name: string; title: string; title_mn: string; description: string; description_mn: string; sensitive: boolean };

/** One app in a store (the person's /me/apps or the workspace's /catalog/apps). */
export type StoreApp = {
  id: string;
  slug: string;
  name: string;
  description: string;
  icon_url: string;
  installed: boolean;
  enabled: boolean;
  core?: boolean;
  manifest: { block?: boolean; external?: { launch_url: string; embed?: 'iframe' | 'new_tab'; sso_client_id?: string; scopes?: string[]; mcp_url?: string } };
};

/** An application the person let in, in this workspace. */
/** An application a team's administrator let in for every member. */

export type Grant = { client_id: string; name: string; client_uri?: string; logo_uri?: string; scopes: Scope[]; granted_at: string };
