package toolchain

import (
	"maps"
	"slices"
	"testing"
)

// TestExtendedDialects holds each form to the versions it is wrong on.
func TestExtendedDialects(t *testing.T) {
	const (
		s3      = "@aws-sdk/client-s3"
		useS3   = "import { S3Client } from \"@aws-sdk/client-s3\";\n"
		cookies = "import { cookies, headers } from \"next/headers\";\n"
		genai   = "from google import genai\n"
		legacy  = "import google.generativeai as genai\n"
		boto    = "import boto3\n"
		pandas  = "import pandas as pd\n"
	)
	next15, next14 := npm("next", "15.1.0"), npm("next", "14.2.3")
	pandas2, pandas1 := uv("pandas", "2.1.0"), uv("pandas", "1.5.3")
	chain3, chain1 := uv("langchain", "0.3.1"), uv("langchain", "0.1.20")
	fresh, old := uv("google-genai", "1.2.0"), uv("google-generativeai", "0.8.3")
	for _, tc := range []struct {
		name, rel, src string
		wrong, right   memTree
	}{
		{"aws 3 on 2", "a.ts", "import AWS from \"aws-sdk\";\nawait s3.send(new PutObjectCommand(p));\n", npm("aws-sdk", "2.1500.0"), npm("aws-sdk", "3.0.0")},
		{"aws 3 on 2, imported", "a.ts", "import {\n  S3,\n  PutObjectCommand,\n} from \"aws-sdk\";\nconst c = new PutObjectCommand(p);\n", npm("aws-sdk", "2.1500.0"), npm("aws-sdk", "3.0.0")},
		{"aws 2 promise on 3", "a.ts", useS3 + "await s3.getObject(p).promise();\n", npm(s3, "3.500.0"), npm(s3, "2.0.0")},
		{"aws 2 promise on its line", "a.ts", useS3 + "await s3.getObject({\n  Key: k,\n})\n  .promise();\n", npm(s3, "3.500.0"), npm(s3, "2.0.0")},
		{"aws 2 namespace on 3", "a.js", "const { KMS } = require('@aws-sdk/client-kms');\nconst s3 = new AWS.S3();\n", npm("@aws-sdk/client-kms", "3.1.0"), npm(s3, "3.1.0")},
		{"aws 2 config on 3", "a.js", useS3 + "AWS.config.update({ region });\n", npm(s3, "3.1.0"), npm(s3, "2.0.0")},
		{"next cookies", "app/a.ts", cookies + "const t = cookies().get(\"t\");\n", next15, next14},
		{"next headers bound", "app/a.ts", cookies + "const h = headers();\nconst x = h.get(\"x\");\n", next15, next14},
		{"next cookies renamed", "app/a.ts", "import { cookies as jar } from \"next/headers\";\njar().set(\"a\", \"b\");\n", next15, next14},
		{"boto3 bound client", "a.py", boto + "queue = boto3.client('sqs')\nqueue.paginate(QueueUrl=u)\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"boto3 client on one line", "a.py", boto + "s3 = boto3.client(\"s3\"); s3.paginate(Bucket=\"b\")\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"boto3 client over lines", "a.py", boto + "s3 = boto3.client(\n    's3',\n    config=Config(retries={'max': 3}),  # (\n)\ns3.wait('x')\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"boto3 session client", "a.py", boto + "self.c = self.session.client('ec2')\nself.c.wait('x')\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"boto3 named client", "a.py", boto + "def f(s3_client):\n    s3_client.wait('bucket_exists')\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"boto3 called at once", "a.py", boto + "boto3.client('s3').paginate(Bucket=b)\n", uv("boto3", "1.34.0"), uv("boto3", "0.0.1")},
		{"genai legacy calls", "a.py", genai + "genai.configure(api_key=k)\n", fresh, old},
		{"genai legacy model", "a.py", "import google.genai as genai\nm = genai.GenerativeModel(n)\n", fresh, old},
		{"genai new calls", "a.py", legacy + "c = genai.Client()\n", old, fresh},
		{"genai new models", "a.py", legacy + "client.models.generate_content(model=m)\n", old, fresh},
		{"fastapi on_event", "a.py", "from fastapi import FastAPI\n@app.on_event(\"startup\")\nasync def f(): ...\n", uv("fastapi", "0.110.0"), uv("fastapi", "0.92.0")},
		{"pandas iteritems", "a.py", pandas + "for k, v in s.iteritems():\n    pass\n", pandas2, pandas1},
		{"pandas ix", "a.py", pandas + "x = t.ix[0]\n", pandas2, pandas1},
		{"pandas append", "a.py", pandas + "df = df.append(row)\n", pandas2, pandas1},
		{"pandas append of a named frame", "a.py", pandas + "out = sales_df.append(row, ignore_index=True)\n", pandas2, pandas1},
		{"pandas append of a new frame", "a.py", pandas + "out = pd.DataFrame(rows).append(row)\n", pandas2, pandas1},
		{"pandas append to a frame read", "a.py", pandas + "df = pd.read_csv(\"a.csv\"); df.append(row)\n", pandas2, pandas1},
		{"pandas append to a series made", "a.py", "import pandas\nseries = pandas.Series(\n    [1, 2],\n)\nshow(series.append(row))\n", pandas2, pandas1},
		{"pandas append to a field", "a.py", pandas + "self.df = self.df.append(row)\n", pandas2, pandas1},
		{"langchain loader beside a base", "a.py", "from langchain.document_loaders import BaseLoader, BlobLoader, TextLoader\n", chain3, chain1},
		{"langchain loader like a base", "a.py", "from langchain.document_loaders import BlackboardLoader\n", chain3, chain1},
		{"langchain chat", "a.py", "from langchain.chat_models import ChatOpenAI\n", chain3, chain1},
		{"langchain chat submodule", "a.py", "from langchain.chat_models.anthropic import ChatAnthropic\n", chain3, chain1},
		{"langchain llms", "a.py", "from langchain.llms import OpenAI\n", chain3, chain1},
		{"langchain embeddings", "a.py", "from langchain.embeddings import OpenAIEmbeddings\n", chain3, chain1},
		{"langchain stores", "a.py", "from langchain.vectorstores import FAISS\n", chain3, chain1},
		{"langchain loaders", "a.py", "from langchain.document_loaders import PyPDFLoader\n", chain3, chain1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := ScanDialect(tc.wrong, whole(tc.rel, tc.src))
			if !ok || n.Class != Dialect || n.Source == "" || n.Since == "" || n.Floor == "" ||
				!noted.MatchString(n.Construct) || !noted.MatchString(n.Rewrite) {
				t.Errorf("wrong version: %+v %v", n, ok)
			}
			if n, ok := ScanDialect(tc.right, whole(tc.rel, tc.src)); ok {
				t.Errorf("right version: %+v", n)
			}
			if n, ok := ScanDialect(memTree{}, whole(tc.rel, tc.src)); ok {
				t.Errorf("no lockfile: %+v", n)
			}
		})
	}
}

// TestExtendedDialectSilent: what reads like a form and is another library's,
// the language's own, or right.
func TestExtendedDialectSilent(t *testing.T) {
	node := npm("aws-sdk", "2.1500.0", "@aws-sdk/client-s3", "3.500.0", "next", "15.1.0")
	moved := npm("@aws-sdk/client-s3", "3.500.0") // no aws-sdk left
	py := uv("boto3", "1.34.0", "fastapi", "0.110.0", "pandas", "2.1.0", "langchain", "0.3.1", "google-genai", "1.2.0")
	const (
		v2sdk   = "import AWS from \"aws-sdk\";\n"
		v3sdk   = "import { S3Client } from \"@aws-sdk/client-s3\";\n"
		cookies = "import { cookies, headers } from \"next/headers\";\n"
	)
	for name, src := range map[string]string{
		"aws 2 on 2":                v2sdk + "await s3.getObject(p).promise();\n",
		"aws 3 on 3":                v3sdk + "await c.send(new PutObjectCommand(p));\n",
		"a file that has both":      v2sdk + v3sdk + "await s3.getObject(p).promise();\nawait c.send(new PutObjectCommand(p));\n",
		"a command bus":             v2sdk + "import { CreateUserCommand } from \"./commands\";\nbus.send(new CreateUserCommand(u));\n",
		"a command of its own":      v2sdk + "class CreateUserCommand {}\nbus.send(new CreateUserCommand(u));\n",
		"a required command":        v2sdk + "const {\n  RunCommand,\n} = require(\"./commands\");\nbus.send(new RunCommand());\n",
		"commander":                 v2sdk + "const program = new Command();\n",
		"mysql2":                    v3sdk + "import mysql from \"mysql2\";\nconst db = mysql.createPool(o).promise();\n",
		"a pool from elsewhere":     v3sdk + "const [rows] = await pool.promise().query(q);\n",
		"the namespace of 3":        "import * as AWS from \"@aws-sdk/client-s3\";\nconst c = new AWS.S3Client({});\n",
		"promise without aws":       "await s3.getObject(p).promise();\n",
		"cookies awaited":           cookies + "const t = (await cookies()).get(\"t\");\nconst jar = await cookies();\njar.get(\"t\");\n",
		"cookies awaited later":     cookies + "const jar = cookies();\nconst t = (await jar).get(\"t\");\n",
		"cookies passed on":         cookies + "const jar = cookies();\nreturn render(jar);\n",
		"cookies chained":           cookies + "const jar = cookies();\njar.then((c) => c.get(\"t\"));\n",
		"another object's headers":  cookies + "const h = response.headers().get(\"x\");\n",
		"cookies of another module": "import { headers } from \"next/headers\";\nimport { cookies } from \"./jar\";\ncookies().get(\"t\");\n",
		"cookies dropped":           cookies + "const _ = cookies();\n",
		"a command function":        v2sdk + "function MyCommand() {}; new MyCommand();\n",
		"AWS required by name":      v3sdk + "const { AWS } = require(\"./aws\"); AWS.config.update({});\n",
		"AWS imported by name":      v3sdk + "import {\n  AWS,\n} from \"./aws\";\nAWS.config.update({});\n",
		"AWS renamed":               v3sdk + "import {\n  sdk as AWS\n} from \"./aws\";\nnew AWS.S3();\n",
		"AWS a parameter":           v3sdk + "function f(AWS) {\n  return new AWS.S3();\n}\n",
		"AWS a typed parameter":     v3sdk + "const f = (x: string, AWS: Sdk) => new AWS.S3();\n",
		"AWS an only parameter":     v3sdk + "const f = AWS => new AWS.S3();\n",
	} {
		for _, tree := range []memTree{node, moved} {
			if n, ok := ScanDialect(tree, whole("lib/a.ts", src)); ok {
				t.Errorf("%s: %+v", name, n)
			}
		}
	}
	// A project that still has version 2 may hand this file one of its clients.
	for _, src := range []string{v3sdk + "await dynamo.get(p).promise();\n", v3sdk + "AWS.config.update({});\n"} {
		if n, ok := ScanDialect(node, whole("lib/a.ts", src)); ok {
			t.Errorf("both locked: %+v", n)
		}
		if _, ok := ScanDialect(moved, whole("lib/a.ts", src)); !ok {
			t.Errorf("only version 3 locked: silent on %q", src)
		}
	}
	for name, src := range map[string]string{
		"boto3 waiter":          "import boto3\nclient = boto3.client('s3')\nclient.get_waiter('x').wait(Bucket=b)\nclient.get_paginator('y').paginate(Bucket=b)\n",
		"a paginator bound":     "import boto3\npaginator = boto3.client(\"s3\").get_paginator(\"list_objects_v2\"); paginator.paginate(Bucket=\"b\")\n",
		"a waiter bound":        "import boto3\nwaiter = session.client(\"ec2\").get_waiter(\"instance_running\")\nwaiter.wait(InstanceIds=[\"i-1\"])\n",
		"a waiter over lines":   "import boto3\nwaiter = boto3.client(\n    \"ec2\",\n).get_waiter(\"x\")\nwaiter.wait()\nother = boto3.client(\"ec2\") \\\n    .get_waiter(\"x\")\nother.wait()\n",
		"a list by default":     "import pandas as pd\nseries = config.get(\"series\", []); series.append({})\n",
		"a parameter":           "import pandas as pd\ndef add(series, p): series.append(p)\n",
		"a bytearray":           "import pandas as pd\nframe = bytearray(); frame.append(1)\n",
		"a frame's list":        "import pandas as pd\nseries = pd.read_csv(f)[\"a\"].tolist()\nseries.append(1)\n",
		"a list of frames":      "import pandas as pd\nframe = pd.read_html(u)\nframe.append(1)\n",
		"a frame bound twice":   "import pandas as pd\nseries = pd.Series(x)\nseries = []\nseries.append(1)\n",
		"langchain blob":        "from langchain.document_loaders import BlobLoader\n",
		"langchain base loader": "from langchain.document_loaders import BaseLoader\n",
		"threads":               "import boto3\nevent.wait(1)\ncond.wait()\nthread.wait()\npage.paginate()\nproc.wait()\n",
		"a client of its own":   "import boto3\nclient = docker.from_env()\nclient.wait('x')\n",
		"docker's client":       "import boto3\ndocker_client.wait('x')\n",
		"a client bound twice":  "import boto3\nclient = boto3.client('s3')\nclient = Other()\nclient.wait('x')\n",
		"client without boto3":  "s3_client.wait('x')\n",
		"fastapi lifespan":      "from fastapi import FastAPI\napp = FastAPI(lifespan=lifespan)\n",
		"fastapi other event":   "from fastapi import FastAPI\n@bus.on_event('message')\ndef f(): ...\n",
		"lists append":          "import pandas as pd\nrows.append(x)\nitems.append(x)\nout.append(x)\nresult.append(x)\ndfs.append(df)\n",
		"a list named as frame": "import pandas as pd\nall_df = []\nall_df.append(df)\n",
		"a parameter's list":    "import pandas as pd\ndef f(frame: list[int]):\n    frame.append(1)\n",
		"six":                   "import pandas as pd\nfor k in six.iteritems(d):\n    pass\n",
		"append without pandas": "df.append(x)\n",
		"langchain split":       "from langchain_community.vectorstores import FAISS\nfrom langchain_openai import ChatOpenAI\nfrom langchain_core.tools import tool\n",
		"langchain's own":       "from langchain.chat_models import init_chat_model\nfrom langchain.embeddings import CacheBackedEmbeddings, init_embeddings\nfrom langchain.chains import LLMChain\nfrom langchain.tools import tool\n",
		"langchain base":        "from langchain.document_loaders.base import BaseLoader\n",
		"google cloud":          "from google.cloud import storage\nimport google.protobuf\ngenai.configure(k)\n",
		"genai's own":           "from google import genai\nc = genai.Client()\nc.models.generate_content(model=m)\n",
		"genai both imported":   "from google import genai\nimport google.generativeai as old\ngenai.configure(k)\n",
	} {
		if n, ok := ScanDialect(py, whole("lib/a.py", src)); ok {
			t.Errorf("%s: %+v", name, n)
		}
	}
	both := uv("google-genai", "1.2.0", "google-generativeai", "0.8.3")
	if n, ok := ScanDialect(both, whole("a.py", "from google import genai\ngenai.configure(k)\n")); ok {
		t.Errorf("genai both locked: %+v", n)
	}
	// A line the file held before the call is not the call's.
	src := "import pandas as pd\ndf = df.append(x)\ny = 1\n"
	held := Change{Rel: "a.py", Src: []byte(src), From: []string{"y = 2"}, To: []string{"y = 1"}}
	if n, ok := ScanDialect(py, held); ok {
		t.Errorf("a line the file held: %+v", n)
	}
}

func TestExtendedSunsetModels(t *testing.T) {
	tree := uv("anthropic", "0.40.0", "openai", "1.50.0", "google-genai", "1.2.0")
	maps.Copy(tree, npm("@anthropic-ai/sdk", "0.30.0", "openai", "4.60.0"))
	legacy := uv("google-generativeai", "0.8.3")
	for _, tc := range []struct {
		name, rel, src string
		tree           memTree
		want           string
	}{
		{"openai", "a.py", "from openai import OpenAI\nm = 'o1-preview'\n", tree, "o1-preview"},
		{"openai js", "a.ts", "import OpenAI from \"openai\";\nconst m = \"o1-mini-2024-09-12\";\n", tree, "o1-mini-2024-09-12"},
		{"anthropic", "a.py", "import anthropic\nm = 'claude-3-haiku-20240307'\n", tree, "claude-3-haiku-20240307"},
		{"anthropic js", "a.ts", "import A from \"@anthropic-ai/sdk\";\nconst m = \"claude-3-7-sonnet-latest\";\n", tree, "claude-3-7-sonnet-latest"},
		{"google", "a.py", "from google import genai\nm = 'gemini-1.5-pro-001'\n", tree, "gemini-1.5-pro-001"},
		{"google legacy", "a.py", "import google.generativeai as genai\nm = genai.GenerativeModel('gemini-pro')\n", legacy, "gemini-pro"},
		{"google not locked", "a.py", "from google import genai\nm = 'gemini-pro'\n", legacy, ""},
		{"google not imported", "a.py", "from google.cloud import storage\nm = 'gemini-pro'\n", tree, ""},
		{"a longer id", "a.py", "from google import genai\nm = 'gemini-pro-latest'\n", tree, ""},
		{"a list of retired ones", "a.py", "from google import genai\nRETIRED = [\n    'gemini-pro',\n]\n", tree, ""},
	} {
		n, ok := ScanDialect(tc.tree, whole(tc.rel, tc.src))
		if ok != (tc.want != "") || n.Construct != tc.want || ok && n.Class != Sunset {
			t.Errorf("%s: %+v %v, want %q", tc.name, n, ok, tc.want)
		}
	}
	for _, ids := range [][]string{append(openAIModels[:], extendedOpenAIModels()...), append(anthropicModels[:], extendedAnthropicModels()...), googleModels()} {
		slices.Sort(ids)
		if len(slices.Compact(slices.Clone(ids))) != len(ids) {
			t.Errorf("an id is listed twice: %q", ids)
		}
		for _, id := range ids {
			if !noted.MatchString(id) {
				t.Errorf("%q", id)
			}
		}
	}
}
