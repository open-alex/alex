import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type Query } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { api, type BootstrapTarget, type NodeInfo } from "@/api/client";
import {
  PAIRING_TTL_SECONDS,
  PAIRING_WATCH_INTERVAL_MS,
  hubUrlFor,
  isLoopbackUrl,
  isPlainHttpUrl,
  pairCommand,
  pairProgress,
  pairTarget,
  type PairProgress,
} from "./pairing";

export interface PendingPair {
  nodeId: string;
  folder: string;
  again: boolean;
  name: string;
  hubUrl: string;
  pairingToken: string;
  bootstrapToken?: string;
  command: string;
  postInstallCommand: string;
  expiresAt: number;
  loopback: boolean;
  plainHttp: boolean;
  isLoopbackListen: boolean;
  detectedUrls: string[];
  installBootstrapAvailable: boolean;
  availableTargets: BootstrapTarget[];
  degradedReason?: string;
  hubVersion?: string;
  hubCommit?: string;
}

export interface PairingState {
  pending: PendingPair | null;
  progress: PairProgress | null;
  matchedNode?: NodeInfo;
  creating: boolean;
  createError: string | null;
  connectedNotice: string | null;
  dismissConnectedNotice: () => void;
  start: (name: string, replace: boolean) => void;
  selectHubUrl: (url: string, persist?: boolean) => Promise<void>;
  clearIfNode: (nodeId: string) => void;
  reset: () => void;
}

export function usePairing(dialogOpen: boolean): PairingState {
  const qc = useQueryClient();
  const [pending, setPending] = useState<PendingPair | null>(null);
  const [expiredToken, setExpiredToken] = useState<string | null>(null);
  const [connectedNotice, setConnectedNotice] = useState<string | null>(null);
  const dialogOpenRef = useRef(dialogOpen);
  dialogOpenRef.current = dialogOpen;

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });

  const nodesQ = useQuery({
    queryKey: ["nodes"],
    queryFn: api.nodes,
    refetchInterval: (query: Query<NodeInfo[]>) => {
      if (!pending || Date.now() >= pending.expiresAt) return false;
      return pairProgress(pending, query.state.data, false) === "connected"
        ? false
        : PAIRING_WATCH_INTERVAL_MS;
    },
  });

  useEffect(() => {
    if (!pending) return undefined;
    const rem = Math.max(0, pending.expiresAt - Date.now());
    const t = window.setTimeout(() => setExpiredToken(pending.pairingToken), rem);
    return () => window.clearTimeout(t);
  }, [pending]);

  const expired =
    pending !== null &&
    (expiredToken === pending.pairingToken || Date.now() >= pending.expiresAt);
  const progress = pending ? pairProgress(pending, nodesQ.data, expired) : null;
  const matchedNode = pending ? nodesQ.data?.find((n) => n.ID === pending.nodeId) : undefined;

  useEffect(() => {
    if (progress !== "connected" || !pending || dialogOpenRef.current) return;
    setConnectedNotice(t`${pending.name} 已连接上线`);
    setPending(null);
  }, [progress, pending]);

  const createMut = useMutation({
    mutationFn: ({ name, nodeId, replace }: { name: string; nodeId: string; replace: boolean }) =>
      api.createPairingToken(name, nodeId, PAIRING_TTL_SECONDS, replace),
  });

  const start = useCallback(
    (rawName: string, replace: boolean) => {
      const clean = rawName.trim();
      if (!clean) return;
      const { nodeId, folder, known } = pairTarget(clean, nodesQ.data ?? []);
      createMut.mutate(
        { name: clean, nodeId, replace },
        {
          onSuccess: (res) => {
            const origin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:9740";
            const hubUrl = hubUrlFor(
              res.public_hub_url || statusQ.data?.public_hub_url,
              origin,
            );
            const availableTargets = res.available_targets ?? [];
            const bootstrapToken = res.install_bootstrap_available ? res.bootstrap_token : undefined;
            setExpiredToken(null);
            setPending({
              nodeId,
              folder,
              again: Boolean(known),
              name: clean,
              hubUrl,
              pairingToken: res.pairing_token,
              bootstrapToken,
              command: pairCommand({ folder, name: clean, hubUrl, token: res.pairing_token, binary: "alex" }),
              postInstallCommand: pairCommand({
                folder,
                name: clean,
                hubUrl,
                token: res.pairing_token,
                binary: "~/.local/bin/alex",
              }),
              expiresAt: Date.parse(res.expires_at) || Date.now() + PAIRING_TTL_SECONDS * 1000,
              loopback: isLoopbackUrl(hubUrl),
              plainHttp: isPlainHttpUrl(hubUrl),
              isLoopbackListen: Boolean(res.is_loopback_listen ?? statusQ.data?.is_loopback_listen),
              detectedUrls: res.detected_urls ?? statusQ.data?.detected_urls ?? [],
              installBootstrapAvailable: Boolean(
                res.install_bootstrap_available && bootstrapToken && availableTargets.length > 0,
              ),
              availableTargets,
              degradedReason: res.degraded_reason,
              hubVersion: res.hub_version,
              hubCommit: res.hub_commit,
            });
          },
        },
      );
    },
    [createMut, statusQ.data, nodesQ.data],
  );

  const selectHubUrl = useCallback(
    async (rawUrl: string, persist = true) => {
      const clean = rawUrl.trim().replace(/\/+$/, "");
      if (!clean) return;
      setPending((prev) => {
        if (!prev) return prev;
        return {
          ...prev,
          hubUrl: clean,
          loopback: isLoopbackUrl(clean),
          plainHttp: isPlainHttpUrl(clean),
          command: pairCommand({
            folder: prev.folder,
            name: prev.name,
            hubUrl: clean,
            token: prev.pairingToken,
            binary: "alex",
          }),
          postInstallCommand: pairCommand({
            folder: prev.folder,
            name: prev.name,
            hubUrl: clean,
            token: prev.pairingToken,
            binary: "~/.local/bin/alex",
          }),
        };
      });
      if (persist && !isLoopbackUrl(clean)) {
        try {
          const { default_permission: _permission, ...cur } = statusQ.data?.runtime_config ?? {};
          await api.updateConfig({ ...cur, public_hub_url: clean });
          void qc.invalidateQueries({ queryKey: ["status"] });
        } catch {
          // Keep the local command override even if persisting public_hub_url fails.
        }
      }
    },
    [qc, statusQ.data?.runtime_config],
  );

  const clearIfNode = useCallback((nodeId: string) => {
    setPending((prev) => (prev?.nodeId === nodeId ? null : prev));
  }, []);

  const reset = useCallback(() => {
    createMut.reset();
    setExpiredToken(null);
    setPending(null);
  }, [createMut]);

  return {
    pending,
    progress,
    matchedNode,
    creating: createMut.isPending,
    createError: createMut.error instanceof Error ? createMut.error.message : null,
    connectedNotice,
    dismissConnectedNotice: () => setConnectedNotice(null),
    start,
    selectHubUrl,
    clearIfNode,
    reset,
  };
}
