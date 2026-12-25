# Workflow

**Монгол** · [English](README.en.md)

GovStack-ийн Workflow building block. Зөвшөөрлийн хүсэлт шийдвэр хүртэл явах зам шиг процессыг
BPMN 2.0-оор зурж нийтэлнэ. Цаашид блок өөрөө ажиллуулна: хүнээс асуух, өөр систем дуудах, мессеж
болон цаг хүлээх, хэрэг бүр хаана явааг харуулах. Түлхүүр, webhook, нийтлэг тохиргоо нь бүх блокийнхтой
адил: [Building block](../../docs/BLOCKS.md).

## Ажиллуулах

```sh
createdb workflow
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/workflow?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Процессын алба" -can workflow.design,workflow.run,workflow.manage,webhooks
go run . key add -name "Үйлчилгээний портал" -can workflow.run,workflow.tasks
go run .
```

| Эрх | Юунд |
| --- | --- |
| `workflow.design` | Процесс, холболт, эхлүүлэгч үүсгэх, нийтлэх: `/processes`, `/v1/processes`, `/v1/connections`, `/v1/triggers` |
| `workflow.run` | Процесс олох, эхлүүлэх, явцыг нь харах, зогсоох, мессеж, дохио илгээх: `/processes`, `/instances`, `/v1/messages`, `/v1/signals` |
| `workflow.tasks` | Хүний өмнөөс даалгаврыг нь авах, гүйцэтгэх: `/v1/tasks` |
| `workflow.manage` | Аль ч явцыг дотор нь орж харах, засах, түр зогсоох, лог унших: `/v1/overview`, `/v1/instances`, `/v1/log` |
| `workflow.people` | Хүн, бүлгийг SCIM 2.0-оор шинэчлэх: `/scim/v2` |
| `webhooks` | Үйл явдал: `instance.changed`, `task.created` |

| Тохиргоо | Юунд |
| --- | --- |
| `WORKFLOW_TIME_ZONE` | Давтамж, мөн бүсгүй бичсэн огнооны цагийн бүс, жишээ нь `Asia/Ulaanbaatar`. Заагаагүй бол UTC |

Энэ бүхэн блокийн хуудсанд ч бий. Хуудас нь платформын таб болж нээгдэнэ: зурагч, тойм, зурагтай
явц, даалгавар, эхлүүлэгч, холболт, хүмүүс, лог.

## Процесс зурах

Хуудсанд *Шинэ процесс* гэж ороод зурна, эсвэл өөр хэрэгслийн `.bpmn` файлаас эхэлнэ.
Систем бол файлаа шууд илгээнэ. Тэр дороо нийтлэгдэнэ:

```sh
jq -Rs '{name: "Барилгын зөвшөөрөл", processBody: [{code: "bpmn", value: .}]}' permit.bpmn |
  curl https://workflow.example.mn/processes -H "Authorization: Bearer $KEY" --data-binary @-
```

BPMN нь юуны дараа юу болохыг хэлдэг. Түүний заадаггүй зүйлийг манай өргөтгөлөөр бичнэ. Зурагч үүнийг
өөрөө бичдэг, бусад хэрэгсэл хэвээр нь үлдээдэг:

```xml
<definitions xmlns="http://www.omg.org/spec/BPMN/20100524/MODEL"
             xmlns:nexus="https://github.com/govstack-mn/nexus-govstack/bpmn">
  <process id="permit" name="Building permit" isExecutable="true">
    <startEvent id="asked">
      <extensionElements><nexus:field name="area" type="number" required="true"/></extensionElements>
    </startEvent>
    <sequenceFlow id="f1" sourceRef="asked" targetRef="look"/>
    <userTask id="look" name="Look at it">
      <extensionElements>
        <nexus:task groups="clerks" due="P3D"/>
        <nexus:field name="good" title="Can it be built?" type="yes-no" required="true"/>
      </extensionElements>
    </userTask>
    <sequenceFlow id="f2" sourceRef="look" targetRef="which"/>
    <exclusiveGateway id="which" default="f4"/>
    <sequenceFlow id="f3" sourceRef="which" targetRef="record">
      <conditionExpression>good &amp;&amp; area &lt; 500</conditionExpression>
    </sequenceFlow>
    <sequenceFlow id="f4" sourceRef="which" targetRef="refused"/>
    <serviceTask id="record" name="Write it into the register">
      <extensionElements>
        <nexus:call connection="registries" method="POST" path="/data/permits/latest/create" retries="5">
          <nexus:body>({write: {content: {Area: area}}})</nexus:body>
        </nexus:call>
        <nexus:output name="number" value="response.body.content.Number"/>
      </extensionElements>
    </serviceTask>
    <sequenceFlow id="f5" sourceRef="record" targetRef="granted"/>
    <endEvent id="granted"/>
    <endEvent id="refused"/>
  </process>
</definitions>
```

Юу ажиллах вэ:

| | |
| --- | --- |
| Алхам | хүний даалгавар, систем дуудах, скрипт, мессеж илгээх, хүлээх, гар ажил, энгийн алхам, дэд процесс, өөр процесс дуудах, эдгээрийн аль нь ч жагсаалтаар давтагдана |
| Салаа | аль нэг зам, хэд хэдэн зам, зэрэг, аль түрүүлсэн үйл явдал |
| Үйл явдал | эхлэл, төгсгөл, дунд, хил дээрх (алхмыг таслахгүй нь ч): цаг, мессеж, дохио, алдаа, бүгдийг зогсоох |
| Зөвхөн зурагдана | оролцогч, эгнээ, баримт, өгөгдлийн сан, бүлэглэл, тайлбар, оролцогч хоорондын мессежийн сум |

Business rule task, event sub-process, compensation, complex gateway мэт өөр зүйлтэй файлыг авахгүй бөгөөд
аль нь ажиллахгүйг нэрээр нь хэлнэ. Алдаатай ноорог ч нийтлэгдэхгүй: `POST /v1/check` юу ч
хадгалахгүйгээр алдааг жагсаана.

Нөхцөл, скрипт, утгыг JavaScript-ээр бичнэ. Процессын утгыг нэрээр нь, байхгүй байж болох бол
`vars.name` гэж уншина. Скрипт утгыг `vars`-аар өөрчилнө. Файл, сүлжээ, серверт хүрэхгүй, нэг секунд
эсвэл 256 MB-аас хэтэрвэл зогсоно. Блок үүнийг скриптийн алхам хооронд шалгана. Регуляр илэрхийлэл
секундийн дараа өөрөө зогсоно. 4 MB-аас урт текстийг давтах, нийлүүлэх, хуваахгүй. Нэг алхамд маш
их зүйл хийх бусад үйлдлийг зогсоож чадахгүй: хэдэн зуун сая элементтэй жагсаалт дүүргэх, хэдэн
зуун мянган давхар жагсаалтыг бичих, урт текстээс урагшаа хардаг хэв загварын олон тохиолыг солих
гэх мэт. Тэгвэл ажил гүйцэтгэгч нь гацна, эсвэл санах ой дуусч блокийн тэр хувь унтарна. Иймд
`workflow.design` эрхийг зөвхөн блокийг итгэж болох хүнд өгч, контейнерт нь санах ойн хязгаар тавина.

Нийтэлсэн хувилбар өөрчлөгдөхгүй. Явж байгаа процесс эхэлсэн хувилбараараа дуусна.

## Процесс эхлүүлэх

```sh
curl https://workflow.example.mn/processes/permit/start -H "Authorization: Bearer $KEY" \
  -d '{"processStartedBy": "bat", "values": {"area": 120}}'
```

- Хариу нь тэр дороо 201, `id`-тай. `?wait=30` гэвэл дуустал хамгийн ихдээ 50 секунд хүлээнэ: дууссан бол
  утгатай нь 200, амжаагүй бол 202.
- `Idempotency-Key` толгойтой бол хоёр удаа хүссэн ч нэг л удаа эхэлнэ.
- `X-WorkflowBB-User` нь дуудаж буй систем дээрх хүнийг, `Information-Mediator-Client` нь
  байгууллагыг хэлнэ. Хоёуланг нь логт хадгална.
- `GET /instances/{id}` явцыг хэлнэ. Утгыг нь зөвхөн эхлүүлсэн систем харна.

Процесс өөрөө ч эхэлнэ: товлосон цагт, давтамжаар (`0 9 * * 1-5`, `R/PT1H`), өөр процесс дууссан эсвэл
гацсаны дараа (`/v1/triggers`), эхлэл дээр нь заасан мессеж, дохио ирэхэд. Процесс унтраастай
байхад өнгөрсөн цагийг нөхөж эхлүүлэхгүй. Процессууд бие биеэ 50 удаа дараалан эхлүүлбэл
дараагийнх нь эхлэхгүй. Нэг цагаас удаан явсны эцэст мессеж, дохиогоор дараагийнхыг эхлүүлдэг нь
үүнд тооцогдохгүй.

## Хүмүүс

Хүний даалгавар нь бүлэгт, нэг хүнд, эсвэл хэн бүхэнд зориулагдана. Портал өөр дээрээ нэвтэрсэн
хүний өмнөөс асууна. Хүн нь мөн эсэхийг портал хариуцна:

```sh
curl https://workflow.example.mn/v1/tasks -H "Authorization: Bearer $PORTAL" -H 'X-WorkflowBB-User: bat'
curl https://workflow.example.mn/v1/tasks/$TASK/complete -H "Authorization: Bearer $PORTAL" -H 'X-WorkflowBB-User: bat' \
  -d '{"values": {"good": true}}'
```

Хүн, бүлгийг OpenIAM мэт хэрэглэгч удирддаг системүүдийн стандарт SCIM 2.0-оор шинэчилнэ, эсвэл хуудсанд
нэмнэ. Процессыг ямар бүлгийн хүн эхлүүлж болохыг зааж болно.

## Бусад систем, бусад процесс

- Систем дуудах алхам *холболтоор* явна: https хаяг, түлхүүр нь байгаа толгойтой нь. Түлхүүрийг
  шифрлэж хадгалах ба хэзээ ч харуулахгүй. Амжилтгүй бол 10, 20 секунд гэх мэтээр завсарлаж `retries`-д
  заасан удаа дахин дуудна. `Idempotency-Key` нь ижил байна.
- Мессеж нэр, түлхүүр нь таарч хүлээж байгаа ганц процесст очно. Процессын илгээсэн мессежийг хүлээж
  амжаагүй хүлээн авагчид нь зориулж долоо хоног, гаднаас ирснийг (`POST /v1/messages`)
  `keepSeconds`-д заасан хугацаанд хадгална. Дохио хүлээж байгаа бүгдэд хүрнэ.
- Холболттой мессеж өөр байгууллагад очно: [Messaging](../messaging/README.md) блокоор, эсвэл
  Information Mediator-аар нөгөө талын `/v1/messages` руу.

## Алдаа гарвал

Алдааг эхлээд тэр алхмын хил дээр кодыг нь (`HTTP_404`, `CALL_FAILED`, `SCRIPT`, эсвэл скриптийн
`throw {code: 'POOR'}`) хүлээж байгаа үйл явдал, дараа нь гаднах дэд процессынх барина. Барих нь
байхгүй бол процесс тэндээ `failed` болж хүн хүлээнэ. Админ утга эсвэл холболтыг нь засаад дахин
оролдоно, эсвэл алхмыг алгасна. Зөвхөн өөрийнхөө алдааны төгсгөлд хүрсэн процесс бүрмөсөн дуусна.

`GET /v1/overview` хэд нь явж байгаа, гацсан, хоцорсныг харуулна. Таван минутын өмнө хийгдсэн
байх ёстой зүйл үлдсэн бол `healthy` нь false болно.

## Хэд хэдэн хуулбар

Нэг өгөгдлийн сан дээр хэдэн ч хуулбар ажиллуулж болно. Алхам бүр нэг транзакц бөгөөд нэг хуулбарын
авсныг өөр нь авахгүй. Өөр систем дуудах нь ганц үл хамаарах зүйл, үүнийг ямар ч хөдөлгүүр бүрэн
хааж чадахгүй: хуулбар дуудсаныхаа дараа, хариуг бичихээс өмнө унтарвал ижил `Idempotency-Key`-тэй
дахин дуудна.

## Юу хадгалдаг

Процессын утга, даалгавар, мессеж, хүний нэр, хаяг, холболтын толгойг блокийн түлхүүрээр
(`BLOCK_SECRET`) шифрлэнэ. Хэрэглэгчийн нэр, бүлэг, алхмын нэр, алдааны бичвэрийг шифрлэхгүй. Лог нь хэн,
хэзээ, хэний өмнөөс, аль байгууллагаас юу хийснийг хэлнэ. Утга агуулахгүй, зөвхөн нэмэгдэнэ. Дууссан
процессыг тохиргоонд нь заасан хоногоор хадгална.

Бүх API `/openapi.json` дээр. `/processes`, `/instances`-ээр эхэлсэн нь GovStack-ийн Workflow API.
Түүний 18 тестээс 6 нь давдаг, үлдсэн 12 нь хаана ч давах боломжгүй:
[яагаад](../../docs/GOVSTACK.md#workflow).
