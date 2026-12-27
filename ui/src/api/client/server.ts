import type { PeerTransferSnapshot } from "../../peerTransferTypes";
import { getJSON } from "../http";
import { platformRequest } from "./platform";
import type { Health } from "../server";

export const serverApi = {
  health: () => getJSON<Health>("/api/v1/healthz"),
  peerTransfers: (transferId: string, reason: string) => platformRequest<PeerTransferSnapshot>(
    "peer_transfer.read",
    0,
    reason,
    "GET",
    `/api/v1/platform/peer-transfers?transfer_id=${encodeURIComponent(transferId)}`,
  ),
};
