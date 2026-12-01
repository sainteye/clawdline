/** Keep launch routes for all choices on the machines that answered. */
export function placeInventory(answers, keep, previousRoutes, cloudPlaceID) {
    const places = [];
    const assistants = new Map();
    const routes = new Map();
    const result = { places, assistants: [] };
    for (const answer of answers) {
        const routePlace = (place) => {
            if (!place || typeof place.id !== "string" || !place.id) return null;
            const id = cloudPlaceID(answer.machine, place.id);
            routes.set(id, { machine: answer.machine, id: place.id, path: place.path || "" });
            return { ...place, id, machine: answer.machine };
        };
        places.push(...answer.places.map(routePlace).filter(Boolean));
        // The new Session sheet names its destination. The legacy fleet read
        // still returns recent directories across all responding machines.
        if (answers.length === 1 && answer.projectCatalog) {
            const catalog = answer.projectCatalog;
            result.project_catalog = Array.isArray(catalog.places)
                ? { places: catalog.places.map(routePlace).filter(Boolean), unavailable: catalog.unavailable === true }
                : { places: [], unavailable: true };
        }
        for (const assistant of answer.assistants) {
            const id = assistant?.id;
            if (typeof id === "string" && id && !assistants.has(id)) assistants.set(id, assistant);
        }
    }
    for (const [id, route] of previousRoutes) {
        if (keep(route.machine) && !routes.has(id)) routes.set(id, route);
    }
    result.assistants = [...assistants.values()];
    return { routes, result };
}
