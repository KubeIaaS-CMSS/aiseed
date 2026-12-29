import { getJSON } from "../http";
import { platformRequest } from "./platform";
import type { PlatformSSHKey } from "../ssh";

export const sshApi = {
  platformSSHKey: () => getJSON<PlatformSSHKey>("/api/v1/ssh-key"),
  rotatePlatformSSHKey: (reason = "rotate platform SSH key") =>
    platformRequest<PlatformSSHKey>("node.ssh_key.write", 0, reason, "POST", "/api/v1/ssh-key/rotate"),
  importPlatformSSHKey: (privateKeyPEM: string, reason = "import platform SSH key") =>
    platformRequest<PlatformSSHKey>("node.ssh_key.write", 0, reason, "PUT", "/api/v1/ssh-key", { private_key_pem: privateKeyPEM }),
};
