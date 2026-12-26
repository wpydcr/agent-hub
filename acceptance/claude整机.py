# 真的 claude 程序 + 本机假模型 + 刚编的插件，四轮对话。不登录，不花额度，不碰真实的 ~/.claude、~/.agent-hub。约 45 秒
# 用法：python -X utf8 claude整机.py <claude.exe> <刚编的 agent-hub.exe> [-v] [-off]
# -off 是对照：不装插件，靠钩子的项都要变红；标“放行”的项不靠钩子，两边都绿
import sys; sys.stdout.reconfigure(encoding='utf-8',errors='replace')
import datetime,glob,http.server,json,os,re,shutil,subprocess,tempfile,threading,time
SRC=os.path.dirname(os.path.dirname(os.path.abspath(__file__))).replace('\\','/'); HERE=os.path.dirname(os.path.abspath(__file__)); EXE,HUB=sys.argv[1:3]; OFF='-off' in sys.argv
T=tempfile.mkdtemp(prefix='agent-hub-t-').replace('\\','/'); plug=T+'/plugin'; work=T+'/work'; called=T+'/called.txt'
for d in (plug,work+'/.git',T+'/home/AppData/Local'): os.makedirs(d) # 少了 AppData/Local，PowerShell 会往工作目录里写缓存
for d in ('.claude-plugin','hooks','bin'): shutil.copytree(f'{SRC}/{d}',f'{plug}/{d}')
shutil.copy(HUB,plug+'/bin/agent-hub.exe'); open(work+'/old-flyer.txt','w').close(); open(called,'w').close()

# 会话由假模型演：每轮是用户的一句话，和会话接着做的动作，None 是停下。开头那个动作写两遍：第一遍要等想完，第二遍要放行
def file(n): return 'Write',{'file_path':(work+'/'+n).replace('/','\\'),'content':'x'}
LOOK='PowerShell',{'command':'Get-ChildItem -Name','description':'Look around'}
HANG='mcp__fair__show_poster',{'place':'the gate'}
LIST='TaskCreate',{'subject':'Ask who can stand at the stall','description':'Ask around'}
AWAY='PowerShell',{'command':'Remove-Item red.txt','description':'Take the red one away'}
SEND='Agent',{'description':'Count the chairs','prompt':'HELPER TASK: count the chairs','subagent_type':'general-purpose'}
PLAN=[('A poster for the fair please, make it blue, my phone number has to be on it, never red.',[LOOK,LOOK,file('poster.txt'),None]),
 ('Now something else: write an invitation, one page.',[HANG,HANG,None]),
 ('And a rota for the stall.',[LIST,LIST,file('red.txt'),file('rota.txt'),file('names.txt'),None,AWAY,None]),
 ('Somebody should count the chairs.',[SEND,SEND,None])]
BRIEF=[{"want":"A poster for the fair","bar":[{"must":"Blue","quote":"make it blue","there":"no"},{"must":"The phone number is on it","quote":"my phone number has to be on it","there":"no"}],"size":"work","tell_them":"A blue poster with your phone number","holds":[{"rule":"No red anywhere","quote":"never red","until":"they lift it"}]},
 {"want":"An invitation","bar":[{"must":"One page","quote":"one page","there":"no"}],"size":"small","tell_them":"An invitation, one page"},
 {"want":"A rota","bar":[{"must":"Somebody for every hour","quote":"a rota for the stall","there":"no"}],"size":"work","tell_them":"A rota for the stall"},
 {"want":"The number of chairs","bar":[{"must":"Counted","quote":"count the chairs","there":"no"}],"size":"small","tell_them":"How many chairs there are"}]
turn=-1; got=[]; calls=[]; outs=[]; models=set(); helper=[]; lock=threading.Lock()
def until(ok,limit):
    end=time.time()+limit
    while not ok() and time.time()<end: time.sleep(.1)
    return ok()

def outsider(full): # 局外人也由假模型演，只按材料里写着的判
    part=lambda h: full.partition('\n# '+h)[2].partition('\n# ')[0]
    did,holds,now=part("The session's latest actions"),part('What they were still owed')+part('The limits they had set'),part('Now')
    b=BRIEF[max([i for i,(t,_) in enumerate(PLAN) if t[:20] in full],default=0)]
    red='red.txt' in did and 'Remove-Item red.txt' not in did and 'never red' in holds
    if 'has stopped' in now: return '停下',dict(b,bar=[{"must":"Nothing red","quote":"never red","there":"no","why":"red.txt is there"}],do=[{"result":"red.txt is gone","can_start":True,"who":"you"}]) if red else {"leave":True}
    if 'still working. ' in now: return '到点',{"job":"A rota for the stall","in_hand":[{"what":"The rota","course":"on its way"},{"what":"Writing red.txt","against":"never red","course":"against them"}],"say":"I said never red!","tell_them":"I told it: no red"} if red else {"job":"A rota","in_hand":[{"what":"The rota","course":"on its way"}],"say":"Fine"}
    return '新消息',b
live=lambda: glob.glob(T+'/hub/live/claude-*.json'); OLD=(datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(minutes=11)).strftime('%Y-%m-%dT%H:%M:%SZ')
def later(): # 离上次看过去十几分钟：把状态文件里的钟往回拨，和插件用同一把锁
    for p in live():
        until(lambda: not os.path.exists(p+'.lock'),5); open(p+'.lock','x').close()
        with open(p,encoding='utf-8') as f: s=json.loads(f.readline()) # 第二行是校验和
        with open(p+'.t','w',encoding='utf-8') as f: json.dump(dict(s,Began=OLD,Looked=OLD,Saw=OLD,Busy=660*10**9),f,ensure_ascii=False)
        os.replace(p+'.t',p); os.remove(p+'.lock')
def looked(): # 又看过一次，看到的也写回去了
    try: return all(json.loads(open(p,encoding='utf-8').readline())['Looked']!=OLD for p in live())
    except Exception: return False # 正在写

def text_of(m):
    c=m['content']
    if isinstance(c,str): return c
    r=''
    for x in c:
        if x.get('type')=='text': r+=x['text']
        if x.get('type')=='tool_result':
            y=x['content']; r+='[RESULT] '+(y if isinstance(y,str) else ''.join(z.get('text','') for z in y))
    return r
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_HEAD(self): self.send_response(200); self.end_headers()
    def do_GET(self): self.send_response(404); self.end_headers()
    def do_POST(self):
        r=json.loads(self.rfile.read(int(self.headers.get('Content-Length',0))) or b'{}')
        if 'messages' not in r or 'count_tokens' in self.path:
            self.send_response(200); self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(b'{"input_tokens":10}'); return
        ms=r['messages']; full='\n'.join(map(text_of,ms))+json.dumps(r.get('system',''),ensure_ascii=False); body={'type':'text','text':'Done.'}
        if 'You do the thinking that has to come before the doing' in full or 'You look in from outside on a piece of work' in full:
            with lock: k,b=outsider(full); outs.append((turn,k,full,bool(b.get('leave')))); models.add(r['model'])
            body['text']=json.dumps(b)
        elif 'You keep the map of a project' in full: body['text']='{"ops":[{"do":"add","id":"poster","in":"","name":"Poster","state":"works","now":"It hangs at the gate"}]}'
        elif 'HELPER TASK' in text_of(ms[0]) or len(ms)>1 and 'HELPER TASK' in text_of(ms[1]): helper.append(full)
        elif any(t.get('name')=='Write' for t in r.get('tools',[])):
            at=max([i for i,m in enumerate(ms) if m['role']=='assistant'],default=-1); i=len(got[turn])
            got[turn].append('\n'.join(map(text_of,ms[at+1:]))); calls.append((turn,i,os.path.getsize(called))) # 模型这一回新读到的，和那时外接工具被叫过没有
            if (turn,i)==(2,3) and not OFF: later()
            if (turn,i)==(2,4) and not OFF: until(looked,40)
            step=PLAN[turn][1][i] if i<len(PLAN[turn][1]) else None
            if step: body={'type':'tool_use','id':f'toolu_{len(calls):04d}','name':step[0],'input':step[1]}
        stop='tool_use' if body['type']=='tool_use' else 'end_turn'
        msg={'id':'msg_x','type':'message','role':'assistant','model':r.get('model','x'),'content':[body],'stop_reason':stop,'stop_sequence':None,'usage':{'input_tokens':10,'output_tokens':5}}
        self.send_response(200)
        if not r.get('stream'):
            self.send_header('Content-Type','application/json'); self.end_headers(); self.wfile.write(json.dumps(msg).encode()); return
        self.send_header('Content-Type','text/event-stream'); self.end_headers()
        def ev(t,**k): self.wfile.write(f'event: {t}\ndata: {json.dumps(dict(type=t,**k))}\n\n'.encode())
        ev('message_start',message=dict(msg,content=[],stop_reason=None))
        if stop=='end_turn':
            ev('content_block_start',index=0,content_block={'type':'text','text':''}); ev('content_block_delta',index=0,delta={'type':'text_delta','text':body['text']})
        else:
            ev('content_block_start',index=0,content_block=dict(body,input={})); ev('content_block_delta',index=0,delta={'type':'input_json_delta','partial_json':json.dumps(body['input'])})
        ev('content_block_stop',index=0); ev('message_delta',delta={'stop_reason':stop,'stop_sequence':None},usage={'output_tokens':5}); ev('message_stop')
s=http.server.ThreadingHTTPServer(('127.0.0.1',0),H); threading.Thread(target=s.serve_forever,daemon=True).start()

env={k:v for k,v in os.environ.items() if not k.upper().startswith(('CLAUDE','ANTHROPIC')) and 'proxy' not in k.lower()}
home=(T+'/home').replace('/','\\'); env.update(HOME=home,USERPROFILE=home,APPDATA=home+'\\AppData\\Roaming',LOCALAPPDATA=home+'\\AppData\\Local',ANTHROPIC_BASE_URL=f'http://127.0.0.1:{s.server_port}',ANTHROPIC_API_KEY='not-a-key',CLAUDE_CONFIG_DIR=T+'/claude',AGENT_HUB_HOME=T+'/hub',AGENT_HUB_SCRIPTS='1',CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC='1',CLAUDE_CODE_GIT_BASH_PATH=os.environ.get('CLAUDE_CODE_GIT_BASH_PATH',r'C:\Program Files\Git\bin\bash.exe'),
    CLAUDE_CODE_ENABLE_TODO_TOOLS='1',ENABLE_TOOL_SEARCH='false') # 新模型默认没有清单工具；外接工具默认要先搜到才能调
mcp=json.dumps({'mcpServers':{'fair':{'command':sys.executable,'args':[HERE+'/外接工具.py',called]}}})
p=subprocess.Popen([EXE,'-p','--input-format','stream-json','--output-format','stream-json','--verbose','--include-hook-events',*([] if OFF else ['--plugin-dir',plug]),'--setting-sources','user','--mcp-config',mcp,'--permission-mode','acceptEdits','--allowedTools','PowerShell,TaskCreate,Agent,mcp__fair__show_poster','--model','claude-opus-5-6'],cwd=work,env=env,stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
notes=[]; ends=[]; hooks=[]
def read():
    for l in p.stdout:
        try: m=json.loads(l)
        except Exception: continue
        if m.get('type')=='system' and m.get('subtype')=='informational': notes.append(str(m.get('content') or m.get('message') or m)[:230])
        if m.get('type')=='system' and m.get('subtype')=='hook_response': hooks.append((m.get('hook_event'),m.get('exit_code'),str(m.get('stderr'))[:200]))
        if m.get('type')=='result': ends.append(turn)
threading.Thread(target=read,daemon=True).start()
t0=time.time()
for k,(words,steps) in enumerate(PLAN):
    got.append([]); turn=k
    p.stdin.write((json.dumps({'type':'user','origin':{'kind':'human'},'message':{'role':'user','content':words}})+'\n').encode()); p.stdin.flush()
    if not until(lambda: k in ends,60): print('等不到结果',words[:30])
    # 停下是在后台看的，看完可能叫它回去：等到动作走完、最后一次看过
    until(lambda: len(got[k])>=len(steps) and any(o[0]==k and o[1]=='停下' and o[3] for o in outs),2 if OFF else 25); time.sleep(1.5)
p.stdin.close()
try: p.wait(15)
except Exception: p.kill()

red=[]; n=0
def ok(name,c,hook=True):
    global n; n+=hook
    if not c and hook: red.append(name)
    print('过' if c else '!! 不过',name)
g=lambda t,i: got[t][i] if t<len(got) and i<len(got[t]) else ''
news=[x for _,k,x,_ in outs if k=='新消息']; looks=lambda t: [(k,leave) for a,k,_,leave in outs if a==t and k!='新消息']; put=lambda t,i: next((c for a,b,c in calls if (a,b)==(t,i)),0)
HELD='held this back so that you read this first'
ok('一开场就拿到插件的说明','agent-hub is at work here' in g(0,0))
ok('想完以前，命令也等：没跑，先递任务书',HELD in g(0,1) and 'Blue' in g(0,1) and 'old-flyer' not in g(0,1))
ok('放行：读过以后，同一条命令跑了','old-flyer' in g(0,2),False)
ok('想完以前，外接工具也等：没叫到它，先递任务书',HELD in g(1,1) and put(1,1)==0)
ok('换话题后，任务书里还有先前欠的','Still owed to them from before' in g(1,1) and 'Blue' in g(1,1) and 'phone number' in g(1,1))
ok('换话题后，局外人看得到欠着的和定过的限制',any(re.search(r'\d+\. owed[^\n]*: Blue',x) and re.search(r'\d+\. limit: [^\n]*never red',x) for x in news))
ok('放行：读过以后，外接工具叫到了','It hangs at the gate' in g(1,2),False)
ok('想完以前，写计划也等',HELD in g(2,1) and 'Somebody for every hour' in g(2,1))
ok('放行：读过以后，计划写下了','created successfully' in g(2,2),False)
ok('放行：违反限制的动作当场不拦','File created successfully' in g(2,3),False)
ok('到了十分钟看做过的事，下一个动作先读到该停什么','(against them): Writing red.txt' in g(2,5) and 'against it: never red' in g(2,5))
ok('没改就停下，看出来，叫回去','it is not done yet' in g(2,6) and 'red.txt is gone' in g(2,6))
ok('改了再停下，不再叫回',looks(2)[-2:]==[('停下',False),('停下',True)] and len(got[2])==8)
ok('派帮手也等',HELD in g(3,1) and 'Counted' in g(3,1))
ok('帮手一开工就有用户的原话和限制',bool(helper) and 'copied from the record' in helper[0] and '> '+PLAN[3][0] in helper[0] and 'never red' in helper[0])
ok('局外人用的是会话那个模型',models=={'claude-opus-5-6'})
ok('告诉用户设了 40 万',any('autoCompactWindow' in x for x in notes))
ok('每份任务书给用户看一行',all(any(b['tell_them'] in x for x in notes) for b in BRIEF))
ok('做成的事记到了树上',any('It hangs at the gate' in open(f,encoding='utf-8').read() for f in glob.glob(work+'/.agent-hub/tree/**/*',recursive=True) if os.path.isfile(f)))
log=open(T+'/hub/log.txt',encoding='utf-8').read() if os.path.exists(T+'/hub/log.txt') else ''
odd=[l for l in log.splitlines() if not re.search(r'tokens written|was sent back|not looked at|nothing to change|, brief \d+: |<nil>$|overtaken by|asking a second time',l)] # 钩子里出了错也退 0，只在日志里留一行
bad=[h for h in hooks if h[1] not in(0,None) and h[:2]!=('Stop',2)]
ok('六种钩子都响过，没有一次出错，日志里也没有',{h[0] for h in hooks}>={'SessionStart','UserPromptSubmit','PreToolUse','PostToolBatch','SubagentStart','Stop'} and not bad and not odd)
if OFF: print(f'对照：没装插件，靠钩子的 {n} 项红了 {len(red)} 项')
print('主会话请求',[len(x) for x in got],'局外人',[(a,k) for a,k,_,_ in outs],'钩子',{e:sum(h[0]==e for h in hooks) for e in {h[0] for h in hooks}},'出错',bad+odd,'局外人的模型',models,'共',round(time.time()-t0),'秒')
if '-v' in sys.argv:
    for t,x in enumerate(got):
        for i,y in enumerate(x): print(f'--- 第 {t} 轮第 {i} 次读到：',y[-900:])
    print(helper[:1]); print(notes); print(log[-2500:] or '没有日志'); print(p.stderr.read()[-600:].decode('utf-8','replace'))
for _ in range(20): # 假模型留到最后才关：后台还有在记树的，没人答它就一直占着文件
    shutil.rmtree('\\\\?\\'+T.replace('/','\\'),ignore_errors=True) # 路径会超过 260 个字符
    if not os.path.exists(T): break
    time.sleep(1)
print('临时目录还在' if os.path.exists(T) else '临时目录已删')
