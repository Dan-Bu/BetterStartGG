// Shapes served by the Callout server (mirrors startgg.SetFields etc.).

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
  /** Doubles and other team events: maxPlayers > 1. */
  teamRosterSize?: { maxPlayers: number | null } | null;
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
  stations: { nodes: StationInfo[] | null } | null;
}

export interface StationInfo {
  id: ID;
  number: number | null;
}

/** Call order, station split and automatic mode (TO dashboard). */
export interface ScheduleState {
  /** Event ID → name of the TO who switched automatic mode on. */
  auto: Record<string, string>;
  /** Station ID → event ID, for stations that belong to one event (the rest are shared). */
  stations: Record<string, string>;
  /** Event ID → ready sets ("groupId|identifier"), best first. */
  order: Record<string, string[]>;
  /** Sets the TO moved back to ready: automatic mode leaves them alone. */
  held: string[] | null;
  /** Event ID → why automatic mode calls nothing right now. */
  notes: Record<string, string>;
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
  /** This browser came through the internet tunnel. */
  isPublic?: boolean;
  /** Internet address while the tunnel runs. */
  publicUrl?: string;
}

/** Internet access for players (Cloudflare quick tunnel). */
export interface TunnelStatus {
  enabled: boolean;
  state: 'off' | 'downloading' | 'starting' | 'running' | 'error';
  /** Download progress of cloudflared, e.g. "23 of 55 MB". */
  progress?: string;
  url?: string;
  error?: string;
}

export type LadderMode = 'season' | 'season_events' | 'event';
export type LadderMatchState = 'accept' | 'playing' | 'reported' | 'disputed' | 'done' | 'cancelled' | 'voided';

export interface LadderPlayer {
  userId: string;
  tag: string;
  /** Rating before the match. */
  rating: number;
}

export interface LadderMatch {
  id: number;
  ladderId: number;
  season: number;
  scope: string;
  bestOf: number;
  players: [LadderPlayer, LadderPlayer];
  state: LadderMatchState;
  createdAt: number;
  /** Unix ms. */
  acceptBy?: number;
  accepted: [boolean, boolean];
  reportedBy?: string;
  /** Games won by player 1 and 2. */
  score: [number, number];
  confirmBy?: number;
  winner: number;
  delta?: number;
  finishedAt?: number;
  note?: string;
}

export interface LadderStanding {
  place: number;
  userId: string;
  tag: string;
  rating: number;
  wins: number;
  losses: number;
}

export interface LadderPoints {
  place: number;
  userId: string;
  tag: string;
  points: number;
  events: number;
  best: number;
}

export interface LadderView {
  id: number;
  name: string;
  game: string;
  mode: LadderMode;
  bestOf: number;
  points: number[];
  participation: number;
  season: number;
  /** Named season the events are booked into (season_events). */
  seasonId?: number;
  seasonName?: string;
  open: boolean;
  scope: string;
  eventName?: string;
  /** This event's points are booked (into bookedSeason). */
  eventFinished: boolean;
  bookedSeason?: number;
  queue: { userId: string; tag: string; since: number }[];
  standings: LadderStanding[];
  seasonPoints?: LadderPoints[];
}

/** Named season that ladder events are booked into. */
export interface LadderSeason {
  id: number;
  name: string;
  /** Ladder events booked into it. */
  events: number;
}

export interface LadderState {
  /** Server time (Unix ms) when this state was made. */
  now: number;
  ladders: LadderView[];
  /** Newest first. */
  seasons: LadderSeason[];
  matches: LadderMatch[];
  recent: LadderMatch[];
}

/** Points per place a new season_events ladder starts with (same as the server). */
export const DEFAULT_LADDER_POINTS = [20, 16, 13, 11, 9, 7, 5, 4, 3, 2];

export const LADDER_MODES: { mode: LadderMode; label: string; hint: string }[] = [
  { mode: 'season', label: 'Season', hint: 'One rating per player until you end the season.' },
  {
    mode: 'season_events',
    label: 'Season of events',
    hint: 'Fresh ratings every event; ladder places give points, booked into a season you pick, that add up over that season.',
  },
  { mode: 'event', label: 'Event only', hint: 'Fresh ratings every event; nothing is kept.' },
];

export interface SetsEvent {
  groupId: string;
  sets: SetData[];
  /** Identifiers of sets start.gg no longer has (the bracket changed shape). */
  removed?: string[];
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
  /** Entrants this user plays as in the selected events. */
  entrants: { eventId: string; entrantId: string; name: string }[];
}

export type ActionKind = 'call' | 'start' | 'report' | 'reset' | 'station' | 'uncall' | 'unstart';

export interface ReportPayload {
  winnerId: string;
  /** Games won per entrant ID. */
  scores?: Record<string, number>;
  isDQ?: boolean;
  force?: boolean;
}

/** A bracket result a player reported; sent to start.gg once the opponent or a TO confirms. */
export interface SetClaim {
  groupId: string;
  identifier: string;
  userId: string;
  /** The reporter's entrant in the set. */
  entrantId: string;
  tag: string;
  report: ReportPayload;
  state: 'pending' | 'disputed';
  disputedBy?: string;
  createdAt: number;
}

export interface ActionRequest {
  kind: ActionKind;
  groupId: string;
  identifier: string;
  report?: ReportPayload;
  station?: { stationId: string; number: number };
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

export interface Seed {
  id: ID;
  seedNum: number;
  groupSeedNum: number;
  groupId: string;
  entrantId: string;
  name: string;
}

export interface PhaseSeeds {
  phaseId: string;
  /** False once the phase has started (start.gg refuses changes then). */
  editable: boolean;
  seeds: Seed[];
}
