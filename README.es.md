# unevict

[English](README.md) · [العربية](README.ar.md) · **Español**

unevict encuentra los pods de Kubernetes que el kubelet desalojó por almacenamiento efímero local, o está a punto de desalojar, te dice a qué cargas de trabajo pertenecen y qué llena el disco y, donde tú lo autorizas, sube el límite.

Un pod con `limits.ephemeral-storage` o con un `emptyDir.sizeLimit` se desaloja, sin periodo de gracia, en cuanto su capa de escritura, sus logs o sus volúmenes emptyDir pasan el límite. El pod termina en `Failed` con motivo `Evicted`, su controlador arranca otro, y el siguiente llenado vuelve a hacerlo. El kubelet ya mide cada byte que juzga; unevict lee esas cifras, las une con los pods que las tienen y las convierte en una respuesta por carga de trabajo: desalojado o cerca, por qué comprobación, qué lo llenó y el límite que cabría.

Es el hermano de disco de [unthrottle](https://github.com/quenchworks/unthrottle) (CPU) y de [unoom](https://github.com/quenchworks/unoom) (memoria), y parte de las herramientas de [QuenchWorks](https://quench-works.com).

## Cómo funciona

Un único Deployment de operador, sin agente por nodo, sin montajes del host y sin privilegios. Cada 30 segundos:

1. lista los pods y registra cada uno que el kubelet desalojó, con la comprobación que nombra su mensaje;
2. lee el `/stats/summary` de cada nodo a través del proxy de nodos del API server: por contenedor la capa de escritura y los logs, por pod cada volumen emptyDir;
3. agrupa los pods en su Deployment, StatefulSet, DaemonSet o Job, y juzga cada uno sobre una ventana de una hora;
4. escribe un `StorageReport` por carga de trabajo y un Event por cada desalojo nuevo.

El kubelet ejecuta tres comprobaciones en un orden fijo y desaloja con la primera que salta:

| Comprobación | Límite | Qué cuenta |
|---|---|---|
| `emptyDir` | el `sizeLimit` del volumen | ese volumen |
| `pod` | la suma de los `limits.ephemeral-storage` de los contenedores | todos los contenedores y todos los emptyDir |
| `container` | el `limits.ephemeral-storage` del contenedor | su capa de escritura y sus logs |

La comprobación de pod cuenta los volúmenes emptyDir y la de contenedor no, así que un pod con un contenedor y un volumen de caché suele saltar primero por la de pod. Cada informe nombra la comprobación, separa el pico en capa de escritura, logs y volúmenes, y da un **límite sugerido**: 1,5 veces el actual, o el pico más un 25 %, lo que sea mayor, redondeado hacia arriba a un MiB y con tope en 20Gi.

Una comprobación cuenta como **cerca del desalojo** cuando su pico alcanzó el 90 % del límite dentro de la ventana. Un desalojo por presión del nodo (`The node was low on resource: ephemeral-storage`) se cuenta aparte: el pod estaba dentro de sus límites y el nodo se quedó sin espacio, así que no hay límite que subir.

## Probarlo

La imagen y el chart se publican con la primera versión. Hasta entonces, ejecuta el operador desde una copia del repositorio contra tu contexto de kube actual:

```bash
make build
kubectl apply -f charts/unevict/crds/storagereports.yaml
bin/unevict operator
kubectl get storagereports -A
```

```
NAME                 KIND         WORKLOAD         EVICTIONS   USED   NODEPRESSURE   RECOMMENDATION             UPDATED
pod-over-container   Pod          over-container   1           150%                  raise container app, pod   1s
pod-over-emptydir    Pod          over-emptydir    1           150%                  raise emptyDir cache       1s
pod-steady           Pod          steady           0           50%                   within limits              1s
```

`unevict top` da la imagen actual sin instalar nada:

```bash
bin/unevict top -n unevict-e2e
# NAMESPACE    POD             CHECK      NAME   EVICTED  USED  LIMIT  FULL
# unevict-e2e  over-emptydir   emptyDir   cache  yes            64Mi
# unevict-e2e  steady          container  app             32Mi  64Mi   50%
```

## Subir un límite

Nada cambia hasta que una carga de trabajo lo autoriza:

```bash
kubectl annotate deploy/api unevict.quench-works.com/raise=true
kubectl annotate deploy/api unevict.quench-works.com/max=8Gi   # tope opcional
# más tarde, para devolver los primeros valores y dejar la carga en paz:
kubectl annotate deploy/api unevict.quench-works.com/restore=true
```

El operador parchea la plantilla de pod de un Deployment, StatefulSet o DaemonSet: `limits.ephemeral-storage` para las comprobaciones de contenedor y de pod, `sizeLimit` para la de emptyDir. Cada reemplazo va precedido de una prueba del valor que leyó, así que un límite que alguien cambió entretanto hace fallar el parche en vez de sobrescribirse. Una request igual al límite se mueve con él. Los primeros valores se guardan en `unevict.quench-works.com/raised`, y `restore` los devuelve. Una subida solo se vuelve a juzgar con pods creados después de ella, así que el desalojo al que respondió nunca sube el límite dos veces.

Anotar un Namespace autoriza a todas sus cargas de trabajo que no fijan la clave por su cuenta; `raise: "false"` en una carga la excluye. `unevict.quench-works.com/exclude-containers: istio-proxy` deja fuera un sidecar. Sin la autorización, cada informe lleva `proposedPatch`: el parche JSON que aplicaría el operador. Un Pod suelto o un Job solo se informan, porque el almacenamiento efímero no se puede cambiar en un pod en marcha. unevict nunca baja un valor ni quita un límite.

## Valores del chart

| Valor | Por defecto | Significado |
|---|---|---|
| `operator.interval` | `30s` | Cada cuánto se leen las estadísticas del kubelet |
| `operator.window` | `1h` | Historial que usa un juicio |
| `operator.threshold` | `0.9` | Fracción de un límite que debe alcanzar un pico para contar como cerca del desalojo |
| `operator.raiseFactor` | `1.5` | Multiplicador por subida |
| `operator.headroom` | `0.25` | Una subida cubre también el pico más esta fracción |
| `operator.max` | `20Gi` | Tope de cualquier subida |
| `operator.remediate` | `true` | Da permisos de parcheo para las subidas autorizadas; `false` solo informa y propone |

El RBAC del operador es `get` en `nodes/proxy`, lectura de pods y namespaces, creación de events, sus propios StorageReports y, con `remediate`, `list` y `patch` en Deployments, StatefulSets y DaemonSets.

## Desarrollo

```bash
make help        # todos los objetivos
make check       # gofmt, vet, tests, escaneo de CVE, lint del chart
make e2e         # kind: desalojos, informes, events, una subida, restore
make kind-down
```

[DESIGN.md](DESIGN.md) recoge el comportamiento del kubelet en el que se basa unevict, comprobado contra Kubernetes v1.37.4.

## Licencia

[MIT](LICENSE)
