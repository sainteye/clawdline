type Place = { id: string; path?: string; [property: string]: unknown };
type PlaceRoute = { machine: string; id: string; path: string };
type RoutedPlace = Place & { machine: string };
type Assistant = { id: string; [property: string]: unknown };
type PlaceAnswer = {
    machine: string;
    places: Place[];
    assistants: Assistant[];
    projectCatalog?: { places?: Place[]; unavailable?: boolean };
};

/** Keep launch routes for all choices on the machines that answered. */
export function placeInventory(
    answers: readonly PlaceAnswer[], keep: (machine: string) => boolean,
    previousRoutes: ReadonlyMap<string, PlaceRoute>, cloudPlaceID: (machine: string, place: string) => string
) {
    const places: RoutedPlace[] = [];
    const assistants = new Map<string, Assistant>();
    const routes = new Map<string, PlaceRoute>();
    let project_catalog: { places: RoutedPlace[]; unavailable: boolean } | undefined;
    for (const answer of answers) {
        const routePlace = (place: Place): RoutedPlace | null => {
            if (!place || typeof place.id !== "string" || !place.id) return null;
            const id = cloudPlaceID(answer.machine, place.id);
            routes.set(id, { machine: answer.machine, id: place.id, path: place.path || "" });
            return { ...place, id, machine: answer.machine };
        };
        places.push(...answer.places.map(routePlace).filter((place) => place !== null));
        if (answers.length === 1 && answer.projectCatalog) {
            const catalog = answer.projectCatalog;
            project_catalog = Array.isArray(catalog.places)
                ? { places: catalog.places.map(routePlace).filter((place) => place !== null), unavailable: catalog.unavailable === true }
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
    return { routes, result: { places, assistants: [...assistants.values()], ...(project_catalog ? { project_catalog } : {}) } };
}
