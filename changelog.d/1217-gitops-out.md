Removed
- The GitOps export is gone: its page, its menu entry and its `/api/v1/export/gitops` and
  `/api/v1/import/gitops` routes. JSON and YAML exports and backups stay. The files that old GitOps exports
  wrote are not touched. The detail page of an old GitOps entry has **Delete record** to remove it from the
  history. Fixes ginsys/shelly-manager#1217.
