// Shapes served by the BetterStartGG server (mirrors startgg.SetFields etc.).

export type ID = string;

export const SetState = {
  Created: 1,
  InProgress: 2,
  Completed: 3,
  Called: 6,
} as const;

export interface SlotData {
  slotIndex: number | null;
  prereqType: 'seed' | 'set' | 'bye' | string | null;
  prereqId: string | null;
  prereqPlacement: number | null;
  seed: { id: ID; seedNum: number | null } | null;
  entrant: { id: ID; name: string | null } | null;
  standing: { placement: number | null; stats: { score: { value: number | null } | null } | null } | null;
}

export interface SetData {
  id: ID;
  identifier: string | null;
  round: number | null;
  fullRoundText: string | null;
  state: number | null;
  winnerId: number | null;
  displayScore: string | null;
  startedAt: number | null;
  completedAt: number | null;
  updatedAt: number | null;
  wPlacement: number | null;
  lPlacement: number | null;
  totalGames: number | null;
  bestOf: number | null;
  station: { id: ID; number: number | null } | null;
  slots: SlotData[] | null;
}

export interface PhaseGroupInfo {
  id: ID;
  displayIdentifier: string | null;
  state: number | null;
  bracketType: string | null;
  startAt: number | null;
}

export interface PhaseInfo {
  id: ID;
  name: string | null;
  state: string | null;
  bracketType: string | null;
  phaseOrder: number | null;
  groupCount: number | null;
  phaseGroups: { nodes: PhaseGroupInfo[] | null } | null;
}

export interface EventInfo {
  id: ID;
  slug: string | null;
  name: string | null;
  state: string | null;
  numEntrants: number | null;
  startAt: number | null;
  videogame: { id: ID; displayName: string | null } | null;
  phases: PhaseInfo[] | null;
}

export interface Overview {
  id: ID;
  slug: string | null;
  name: string | null;
  state: number | null;
  startAt: number | null;
  endAt: number | null;
  timezone: string | null;
  events: EventInfo[] | null;
}

export interface SyncConfig {
  tournamentSlug: string;
  eventIds: string[] | null;
}

export interface TournamentSnapshot {
  config: SyncConfig;
  overview: Overview | null;
}

export interface SyncStatus {
  hasToken: boolean;
  configured: boolean;
  online: boolean;
  lastSync: number;
  lastError?: string;
  watchedGroups: number;
  pollSeconds: number;
  requestsUsed: number;
  requestsQueued: number;
}

export interface ServerInfo {
  version: string;
  lanUrls: string[];
  isLocal: boolean;
}

export interface SetsEvent {
  groupId: string;
  sets: SetData[];
}

export interface TournamentSummary {
  id: ID;
  slug: string;
  name: string;
  startAt: number;
  endAt: number;
  city?: string;
  numAttendees: number;
  isOwner: boolean;
  recent?: boolean;
  imageUrl?: string;
}

/** Who is logged in on this device (GET /api/me). */
export interface Me {
  loggedIn: boolean;
  loginConfigured: boolean;
  isLocal: boolean;
  userId?: string;
  name?: string;
  isTO?: boolean;
  dev?: boolean;
}

export type ActionKind = 'call' | 'start' | 'report' | 'reset';

export interface ReportPayload {
  winnerId: string;
  /** Games won per entrant ID. */
  scores?: Record<string, number>;
  isDQ?: boolean;
  force?: boolean;
}

export interface ActionRequest {
  kind: ActionKind;
  groupId: string;
  identifier: string;
  report?: ReportPayload;
}

export type OutboxStatus = 'pending' | 'done' | 'conflict' | 'failed' | 'cancelled';

export interface OutboxItem {
  id: number;
  createdAt: number;
  kind: ActionKind;
  groupId: string;
  identifier: string;
  payload: Partial<ReportPayload>;
  actorName: string;
  baseState: number;
  status: OutboxStatus;
  attempts: number;
  lastError?: string;
  doneAt?: number;
}

export interface OutboxSnapshot {
  pending: number;
  conflicts: number;
  failed: number;
  items: OutboxItem[];
}

export interface AuditEntry {
  id: number;
  at: number;
  actor: string;
  device: string;
  action: string;
  detail: Record<string, unknown> | null;
}
