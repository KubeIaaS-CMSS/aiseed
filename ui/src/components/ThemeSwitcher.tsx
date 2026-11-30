import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";

// Preview-only theme toggle. index.html's inline script picks the theme before
// modules load, and tokens.ts / the antd algorithm lock it in at import time,
// so switching must write both localStorage keys and reload the page.
// Glyphs are inline SVG to avoid adding a new icon-library dependency.
export default function ThemeSwitcher({ light = false }: { light?: boolean }) {
  const { t } = useTranslation("theme");
  const isDark = document.documentElement.dataset.theme === "dark";
  const label = t(isDark ? "toLight" : "toDark");
  return (
    <Tooltip content={label}>
      <Button iconOnly variant={light ? "ghost" : "secondary"} size="md" aria-label={label} onClick={() => {
        localStorage.setItem("aiseed.themePreview", "1");
        localStorage.setItem("aiseed.theme", isDark ? "light" : "dark");
        location.reload();
      }}>
        {isDark ? (
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="12" cy="12" r="4" />
            <path d="M12 2v2M12 20v2M4.9 4.9l1.4 1.4M17.7 17.7l1.4 1.4M2 12h2M20 12h2M4.9 19.1l1.4-1.4M17.7 6.3l1.4-1.4" />
          </svg>
        ) : (
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M20.5 14.2A8.5 8.5 0 1 1 9.8 3.5a6.8 6.8 0 0 0 10.7 10.7Z" />
          </svg>
        )}
      </Button>
    </Tooltip>
  );
}
