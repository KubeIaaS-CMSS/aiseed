import { relatedDeletionQuery, type RelatedDeletionPreview } from "../../relatedDeletion";
import type { NetworkRole, NodeNetworks } from "../../networkTypes";
import { getJSON, listQueryString, type List, type ListQuery } from "../http";
import type { CardCheckDetail, CardHealthChecks, CardHealthRecords, CardRef } from "../cardHealth";
import type { CardScheduling } from "../gpus";
import { nodeFilterString, type FSListResponse, type Node, type NodeEnrollmentStatus, type NodeEnrollmentToken, type NodeFacets, type NodeFilter, type NodePage, type NodeReplicas, type NodeScheduling } from "../nodes";
import type { RecoveryOutcome, SSHAuthMode, SSHCredentialInfo, SSHInstallReport, SSHInstallRequest, SSHPrecheckReport, SSHPrecheckRequest } from "../ssh";
import type { NodeDoctorReport } from "../doctor";
import type { NodeRuntime } from "../network";
import type { NodePullProxy } from "../pullSources";
import { platformNodeRequest, platformRequest } from "./platform";

const cardQuery = (card?: CardRef) => (card?.pcie_bdf ? `pcie_bdf=${encodeURIComponent(card.pcie_bdf)}` : card?.uuid ? `uuid=${encodeURIComponent(card.uuid)}` : "");

export const nodesApi = {
  nodes: () => getJSON<List<Node>>("/api/v1/nodes"),
  nodesPage: (query: ListQuery) => getJSON<NodePage>(`/api/v1/nodes?${listQueryString(query)}`),
  nodeFacets: (filter: NodeFilter = {}) => getJSON<NodeFacets>(`/api/v1/nodes/facets?${nodeFilterString(filter)}`),
  nodeEnrollment: () => getJSON<NodeEnrollmentStatus>("/api/v1/node-enrollment"),
  rotateNodeEnrollment: (serverURL: string, reason = "manage node enrollment credential") =>
    platformRequest<NodeEnrollmentToken>("node.enrollment.write", 0, reason, "POST", "/api/v1/node-enrollment", { server_url: serverURL }),
  revokeNodeEnrollment: (reason = "manage node enrollment credential") =>
    platformRequest<NodeEnrollmentStatus>("node.enrollment.write", 0, reason, "DELETE", "/api/v1/node-enrollment"),
  createNode: (
    input?:
      | string
      | {
          name?: string;
          connect_mode?: "agent_dial" | "server_dial";
          server_dial_listen?: string;
          host_address?: string;
          server_url?: string;
        },
    reason = "register node in platform",
  ) => {
    const body = typeof input === "string" ? { name: input } : (input ?? {});
    return platformRequest<{
      node: Node;
      token: string;
      install_command: string;
      server_url?: string;
      server_dial_address?: string;
    }>("node.create", 0, reason, "POST", "/api/v1/nodes", body);
  },
  node: (uuid: string) => getJSON<Node>(`/api/v1/nodes/${uuid}`),
  nodeInstallCommand: (uuid: string, reason: string) =>
    platformNodeRequest<{ install_command: string }>("node.credentials.read", uuid, reason, "GET", `/api/v1/nodes/${encodeURIComponent(uuid)}/install-command`),
  nodeDoctor: (uuid: string) =>
    platformNodeRequest<NodeDoctorReport>("node.doctor.read", uuid, "run node diagnostics", "POST", `/api/v1/nodes/${encodeURIComponent(uuid)}/doctor`),
  updateNodeAccelerator: (uuid: string, accelerator: string) =>
    platformNodeRequest<Node>("node.scheduling.write", uuid, "change node accelerator", "PATCH", `/api/v1/nodes/${encodeURIComponent(uuid)}/accelerator`, { accelerator }),
  updateNodeRuntime: (
    uuid: string,
    runtime: "auto" | "docker" | "nerdctl" | "udocker",
  ) => platformNodeRequest<Node>("node.runtime.write", uuid, "change node runtime", "PATCH", `/api/v1/nodes/${encodeURIComponent(uuid)}/runtime`, { runtime }),
  nodeFSList: (uuid: string, path: string) =>
    platformNodeRequest<FSListResponse>("node.fs.read", uuid, "browse node model files", "GET",
      `/api/v1/nodes/${encodeURIComponent(uuid)}/fs?path=${encodeURIComponent(path)}`,
    ),
  setNodeScheduling: (uuid: string, scheduling: NodeScheduling) =>
    platformNodeRequest<Node>("node.scheduling.write", uuid, "change node scheduling", "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/scheduling`, { scheduling }),
  nodeHealthChecks: (nodeUUID: string, card?: CardRef) => {
    const q = cardQuery(card);
    return getJSON<CardHealthChecks>(`/api/v1/nodes/${encodeURIComponent(nodeUUID)}/health-checks${q ? `?${q}` : ""}`);
  },
  nodeHealthRecords: (nodeUUID: string, opts: { card?: CardRef; check?: string; page: number; pageSize?: number }) => {
    const parts = [cardQuery(opts.card), opts.check ? `check=${encodeURIComponent(opts.check)}` : "", `page=${opts.page}`, `page_size=${opts.pageSize ?? 50}`].filter(Boolean);
    return getJSON<CardHealthRecords>(`/api/v1/nodes/${encodeURIComponent(nodeUUID)}/health-records?${parts.join("&")}`);
  },
  cardCheckDetail: (nodeUUID: string, card: CardRef, check: string) =>
    getJSON<CardCheckDetail>(`/api/v1/nodes/${encodeURIComponent(nodeUUID)}/health-checks/detail?${cardQuery(card)}&check=${encodeURIComponent(check)}`),
  recheckCard: (nodeUUID: string, card: CardRef) =>
    platformNodeRequest<CardCheckDetail>("node.scheduling.write", nodeUUID, "recheck card health", "POST", `/api/v1/nodes/${encodeURIComponent(nodeUUID)}/gpus/recheck`, card.pcie_bdf ? { pcie_bdf: card.pcie_bdf } : { uuid: card.uuid }),
  setCardScheduling: (nodeUUID: string, card: { pcie_bdf?: string; uuid?: string }, scheduling: CardScheduling) =>
    platformNodeRequest<Node>("node.scheduling.write", nodeUUID, "change card scheduling", "PUT", `/api/v1/nodes/${encodeURIComponent(nodeUUID)}/gpus/scheduling`, {
      ...(card.pcie_bdf ? { pcie_bdf: card.pcie_bdf } : { uuid: card.uuid }),
      scheduling,
    }),
  nodeReplicas: (uuid: string) =>
    getJSON<NodeReplicas>(`/api/v1/nodes/${encodeURIComponent(uuid)}/replicas`),
  // evictNode takes every replica off a cordoned or draining node at once,
  // without waiting for replacements.
  evictNode: (uuid: string, reason: string) =>
    platformNodeRequest<{ evicted: string[] }>("node.evict", uuid, reason, "POST", `/api/v1/nodes/${encodeURIComponent(uuid)}/evict`),
  updateNodeLabels: (uuid: string, labels: Record<string, string>) =>
    platformNodeRequest<Node>("node.scheduling.write", uuid, "change node labels", "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/labels`, { labels }),
  renameNode: (uuid: string, name: string) =>
    platformNodeRequest<Node>("node.name.write", uuid, "rename node", "PATCH", `/api/v1/nodes/${encodeURIComponent(uuid)}/name`, { name }),
  nodeDeletionPreview: (uuid: string) => getJSON<RelatedDeletionPreview>(`/api/v1/nodes/${encodeURIComponent(uuid)}/deletion-preview`),
  deleteNode: (uuid: string, force = false, relatedIDs: number[] = []) => {
    const query = [force ? "force=true" : "", relatedDeletionQuery(relatedIDs)].filter(Boolean).join("&");
    return platformNodeRequest<{ status: "deleted"; agent_uninstalled: boolean }>("node.delete", uuid, "remove node from platform", "DELETE", `/api/v1/nodes/${encodeURIComponent(uuid)}${query ? `?${query}` : ""}`);
  },
  upgradeNode: (uuid: string, reason: string) =>
    platformNodeRequest<{ status: string; run_id?: number }>("node.upgrade", uuid, reason, "POST", `/api/v1/nodes/${encodeURIComponent(uuid)}/upgrade`),
  precheckNode: (body: SSHPrecheckRequest, reason = "precheck node installation target") =>
    platformRequest<SSHPrecheckReport>("node.provision.read", 0, reason, "POST", "/api/v1/nodes/precheck", body),
  installNode: (body: SSHInstallRequest, reason = "install agent on node") =>
    platformRequest<SSHInstallReport>("node.provision.write", 0, reason, "POST", "/api/v1/nodes/install", body),
  nodePullProxy: (uuid: string) =>
    getJSON<NodePullProxy>(`/api/v1/nodes/${uuid}/pull-proxy`),
  nodeNetworks: (uuid: string) =>
    getJSON<NodeNetworks>(`/api/v1/nodes/${uuid}/networks`),
  updateManagementRoles: (nodeUUIDs: string[], allow: NetworkRole[], deny: NetworkRole[]) =>
    platformRequest<{ updated: number }>("node.management.batch.write", 0, "change management network roles for selected nodes", "PATCH", "/api/v1/nodes/management-roles", { node_uuids: nodeUUIDs, allow, deny }),
  setManagementRoles: (uuid: string, rolesOff: NetworkRole[]) =>
    platformNodeRequest<NodeNetworks>("node.management.write", uuid, "change node management network roles", "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/management-roles`, { roles_off: rolesOff }),
  /** Restarts the node's container runtime daemon so its proxy takes effect (admin). */
  restartNodeRuntime: (uuid: string, reason: string) =>
    platformNodeRequest<NodeRuntime>("node.runtime.restart", uuid, reason, "POST", `/api/v1/nodes/${encodeURIComponent(uuid)}/runtime/restart`),
  nodeSSH: (uuid: string) =>
    platformNodeRequest<SSHCredentialInfo>("node.credentials.read", uuid, "open node SSH configuration", "GET", `/api/v1/nodes/${encodeURIComponent(uuid)}/ssh`),
  putNodeSSH: (
    uuid: string,
    body: {
      host: string;
      port: number;
      user: string;
      auth_mode: SSHAuthMode;
      password?: string;
      private_key_pem?: string;
      probe?: boolean;
    },
    reason: string,
  ) => platformNodeRequest<SSHCredentialInfo>("node.ssh.write", uuid, reason, "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/ssh`, body),
  /** Records the server address a node's agent dials (admin). */
  putNodeServerURL: (uuid: string, serverURL: string) =>
    platformNodeRequest<Node>("node.address.write", uuid, "change address used by node agent", "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/server-url`, { server_url: serverURL }),
  /** Changes where the server dials a server_dial node (admin). */
  putNodeServerDialAddress: (uuid: string, hostAddress: string) =>
    platformNodeRequest<Node>("node.address.write", uuid, "change address used to dial node agent", "PUT", `/api/v1/nodes/${encodeURIComponent(uuid)}/server-dial-address`, { host_address: hostAddress }),
  deleteNodeSSH: (uuid: string, reason: string) =>
    platformNodeRequest<{ status: string }>("node.ssh.delete", uuid, reason, "DELETE", `/api/v1/nodes/${encodeURIComponent(uuid)}/ssh`),
  probeNodeRecovery: (uuid: string, reason: string) =>
    platformNodeRequest<RecoveryOutcome>("node.recovery.trigger", uuid, reason, "POST", `/api/v1/nodes/${encodeURIComponent(uuid)}/recovery/probe`),
};
