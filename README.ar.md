# unevict

[English](README.md) · **العربية** · [Español](README.es.md)

يجد unevict الـ pods في Kubernetes التي طردها kubelet بسبب التخزين المؤقت المحلي، أو يوشك على طردها، ويخبرك بأحمال العمل التي تنتمي إليها وبما يملأ القرص، ويرفع الحد حيث توافق أنت على ذلك.

الـ pod الذي يحمل `limits.ephemeral-storage` أو `emptyDir.sizeLimit` يُطرد دون مهلة لحظة تتجاوز طبقة الكتابة أو السجلات أو وحدات emptyDir الخاصة به الحد. ينتهي الـ pod بحالة `Failed` وسبب `Evicted`، فيشغّل المتحكم pod جديدًا، ويتكرر الأمر مع الامتلاء التالي. يقيس kubelet أصلًا كل بايت يحكم عليه؛ يقرأ unevict هذه الأرقام ويربطها بالـ pods التي تملكها ويحوّلها إلى جواب لكل حمل عمل: مطرود أو قريب من ذلك، وبأي فحص، وما الذي ملأه، والحد المناسب.

هو شقيق القرص لكل من [unthrottle](https://github.com/quenchworks/unthrottle) (المعالج) و[unoom](https://github.com/quenchworks/unoom) (الذاكرة)، وجزء من أدوات [QuenchWorks](https://quench-works.com).

## كيف يعمل

Deployment واحد للمشغّل، دون وكيل على كل عقدة، ودون ربط مجلدات من المضيف، ودون صلاحيات خاصة. كل 30 ثانية:

1. يسرد الـ pods ويسجّل كل pod طرده kubelet مع الفحص الذي تذكره رسالته؛
2. يقرأ `/stats/summary` لكل عقدة عبر وكيل العقد في خادم الـ API: لكل حاوية طبقة الكتابة والسجلات، ولكل pod كل وحدة emptyDir؛
3. يجمع الـ pods تحت الـ Deployment أو StatefulSet أو DaemonSet أو Job التابعة لها، ويحكم على كل منها خلال نافذة مدتها ساعة؛
4. يكتب `StorageReport` واحدًا لكل حمل عمل، وEvent لكل طرد جديد.

يشغّل kubelet ثلاثة فحوص بترتيب ثابت ويطرد عند أول فحص يُخفق:

| الفحص | الحد | ما يُحتسب |
|---|---|---|
| `emptyDir` | قيمة `sizeLimit` للوحدة | تلك الوحدة |
| `pod` | مجموع `limits.ephemeral-storage` للحاويات | كل الحاويات وكل وحدات emptyDir |
| `container` | قيمة `limits.ephemeral-storage` للحاوية | طبقة الكتابة والسجلات الخاصة بها |

فحص الـ pod يحتسب وحدات emptyDir وفحص الحاوية لا يحتسبها، لذا فالـ pod الذي فيه حاوية واحدة ووحدة تخزين مؤقت يُخفق غالبًا في فحص الـ pod أولًا. كل تقرير يسمّي الفحص، ويقسم الذروة إلى طبقة الكتابة والسجلات والوحدات، ويعطي **حدًا مقترحًا**: مرة ونصف الحد الحالي، أو الذروة مضافًا إليها 25%، أيهما أكبر، مقرّبًا للأعلى إلى MiB كامل وبسقف 20Gi.

يُعد الفحص **قريبًا من الطرد** حين تبلغ ذروته 90% من الحد داخل النافذة. أما الطرد بسبب ضغط العقدة (`The node was low on resource: ephemeral-storage`) فيُحتسب على حدة: كان الـ pod ضمن حدوده ونفدت مساحة العقدة، فلا حد يُرفع.

## جرّبه

تُنشر الصورة والمخطط مع الإصدار الأول. حتى ذلك الحين، شغّل المشغّل من نسخة من المستودع على سياق kube الحالي لديك:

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

يعطي `unevict top` الصورة الحالية دون تثبيت أي شيء:

```bash
bin/unevict top -n unevict-e2e
# NAMESPACE    POD             CHECK      NAME   EVICTED  USED  LIMIT  FULL
# unevict-e2e  over-emptydir   emptyDir   cache  yes            64Mi
# unevict-e2e  steady          container  app             32Mi  64Mi   50%
```

## رفع الحد

لا يتغير شيء حتى يوافق حمل العمل:

```bash
kubectl annotate deploy/api unevict.quench-works.com/raise=true
kubectl annotate deploy/api unevict.quench-works.com/max=8Gi   # سقف اختياري
# لاحقًا، لإعادة القيم الأولى وترك حمل العمل وشأنه:
kubectl annotate deploy/api unevict.quench-works.com/restore=true
```

يعدّل المشغّل قالب الـ pod في الـ Deployment أو StatefulSet أو DaemonSet: قيمة `limits.ephemeral-storage` لفحصي الحاوية والـ pod، وقيمة `sizeLimit` لفحص emptyDir. يسبق كل استبدال اختبارٌ للقيمة التي قرأها، فإذا غيّر أحدهم الحد في الأثناء يفشل التعديل بدل أن يكتب فوقه. والطلب المساوي للحد ينتقل معه. تُحفظ القيم الأولى في `unevict.quench-works.com/raised`، ويعيدها `restore`. لا يُحكم على رفع جديد إلا من pods أُنشئت بعد الرفع السابق، فالطرد الذي أجاب عنه لا يرفع الحد مرتين.

وسم Namespace يُدخل كل أحمال العمل فيه التي لا تضبط المفتاح بنفسها؛ والقيمة `raise: "false"` على حمل عمل تُخرجه. و`unevict.quench-works.com/exclude-containers: istio-proxy` تُبقي حاوية جانبية خارج الرفع. دون الموافقة، يحمل كل تقرير `proposedPatch`: تعديل JSON الذي كان المشغّل سيطبقه. الـ Pod المستقل والـ Job يُبلَّغ عنهما فقط، لأن التخزين المؤقت لا يمكن تغييره على pod يعمل. لا يخفض unevict أي قيمة أبدًا ولا يزيل حدًا.

## قيم المخطط

| القيمة | الافتراضي | المعنى |
|---|---|---|
| `operator.interval` | `30s` | كل كم تُقرأ إحصاءات kubelet |
| `operator.window` | `1h` | السجل الذي يستخدمه الحكم |
| `operator.threshold` | `0.9` | نسبة الحد التي يجب أن تبلغها الذروة ليُعد الفحص قريبًا من الطرد |
| `operator.raiseFactor` | `1.5` | المضاعف في كل رفع |
| `operator.headroom` | `0.25` | يغطي الرفع أيضًا الذروة مضافًا إليها هذه النسبة |
| `operator.max` | `20Gi` | سقف أي رفع |
| `operator.remediate` | `true` | يمنح صلاحيات التعديل للرفع الموافق عليه؛ القيمة `false` تُبلّغ وتقترح فقط |

صلاحيات المشغّل هي `get` على `nodes/proxy`، وقراءة الـ pods والـ namespaces، وإنشاء الـ events، وتقارير StorageReport الخاصة به، ومع `remediate` صلاحيتا `list` و`patch` على Deployments وStatefulSets وDaemonSets.

## التطوير

```bash
make help        # كل الأهداف
make check       # gofmt وvet والاختبارات وفحص الثغرات وفحص المخطط
make e2e         # kind: الطرد والتقارير والأحداث ورفع واحد والاستعادة
make kind-down
```

يوثّق [DESIGN.md](DESIGN.md) سلوك kubelet الذي يقوم عليه unevict، بعد التحقق منه على Kubernetes v1.37.4.

## الرخصة

[MIT](LICENSE)
