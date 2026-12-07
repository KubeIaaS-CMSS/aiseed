import { shellQuote } from "./shellQuote";

// An empty directory is left to the script, whose default depends on the
// node (/opt/aiseed on Linux, ~/aiseed on a Mac); a typed one, even
// /opt/aiseed, is passed as given. Both the per-node command and the shared
// enrollment command carry these same two options.
export function appendInstallOptions(command: string, installDir?: string, noSystemd?: boolean): string {
  const dir = installDir?.trim()
    ? ` --install-dir ${shellQuote(installDir.trim())}`
    : "";
  return command + dir + (noSystemd ? " --no-systemd" : "");
}
