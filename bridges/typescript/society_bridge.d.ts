export interface ProviderDescriptor {
  providerId: string;
  platform: string;
  displayName: string;
  description: string;
  version: string;
  remote: boolean;
  nodeId: string;
  capabilities: {
    staticCaps: string[];
  };
}

export interface BridgeCommand {
  commandId: string;
  accountId: string;
  providerId: string;
  method: string;
  payloadProto?: string;
  payloadJson?: string;
  idempotencyKey?: string;
  timeoutMs?: number;
  metadata?: Record<string, string>;
}

export interface WatchCommandsFrame {
  command?: BridgeCommand;
  control?: {
    kind?: string;
    message?: string;
    timestamp?: string;
  };
}

export type CommandHandler = (cmd: BridgeCommand) => Promise<unknown> | unknown;

export interface BridgeClientOptions {
  name?: string;
  version?: string;
  providers?: ProviderDescriptor[];
  apiKey?: string;
  labels?: Record<string, string>;
}

export function encodeEnvelope(payload: Record<string, unknown>, flags?: number): Buffer;

export function makeProviderDescriptor(opts: {
  providerId: string;
  displayName: string;
  nodeId: string;
  staticCaps: string[];
  platform?: string;
  description?: string;
  version?: string;
}): ProviderDescriptor;

export class BridgeClient {
  constructor(baseUrl: string, nodeId: string, opts?: BridgeClientOptions);
  callUnary(service: string, method: string, payload: Record<string, unknown>, timeoutMs?: number): Promise<any>;
  registerNode(): Promise<any>;
  heartbeat(opts?: {
    status?: string;
    activeAccountIds?: string[];
    accountStatuses?: Record<string, string>;
  }): Promise<any>;
  reportResult(
    commandId: string,
    opts?: {
      ok?: boolean;
      payload?: unknown;
      payloadJson?: string;
      errorCode?: string;
      errorMessage?: string;
      retryable?: boolean;
    }
  ): Promise<any>;
  pushEvents(events: Array<Record<string, unknown>>): Promise<any>;
  watchCommands(opts?: {
    maxInflight?: number;
    heartbeatIntervalMs?: number;
    signal?: AbortSignal;
  }): AsyncGenerator<WatchCommandsFrame, void, unknown>;
  runWorker(
    handlers: Record<string, CommandHandler>,
    opts?: {
      signal?: AbortSignal;
      onReady?: () => void;
      reconnectDelayMs?: number;
      heartbeatIntervalMs?: number;
      activeAccountIds?: () => string[];
    }
  ): Promise<void>;
}
