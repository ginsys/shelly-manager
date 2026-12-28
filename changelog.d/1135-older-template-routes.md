Security
- The older template routes, `/api/v1/config/templates` and `/api/v1/config/templates/{id}`, are removed:
  their answers held saved passwords. A script uses `/api/v1/config/templates/new`: the list is in
  `data.templates` and one template in `data.template`. Fixes ginsys/shelly-manager#1135.
