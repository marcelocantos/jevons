-- Copyright 2026 Marcelo Cantos
-- SPDX-License-Identifier: Apache-2.0

-- Silent practice. Only the evaluator sees fixes. All writes below build
-- small categorical facts explicitly, never serialise the evaluator state.
local clock = require("clock")
local facts = require("facts")
local json = require("json")
local encode = require("applets").encode
local geo = require("geofence")
local system = require("system")
local decide = require("decide")
local phrase = require("phrase")
local acknowledge = require("acknowledge")
local S = require("state")
local M = {}

local WEEK, REST = 7*86400*1000, 15*60*1000
local BURST, PIN = 600, 45
-- Two ten-minute bursts at one fix per ten seconds. A day beside a
-- circle stops here instead of keeping the receiver awake. Motion wakes
-- and rechecks stop at ROAMING; the rest is kept for a circle crossing, so
-- a busy morning cannot take the evening's arrival.
local FINE_BUDGET, ROAMING = 120, 80
local METRES = 111195 -- mean spherical metres per degree
local rows, rules, circles = {}, {}, {}
local epoch, confirmed, signature = 0, 0, nil
local status, pin, problem, motion, destination, lastMotion
-- The note in the conversation for the place being saved, and what to call
-- the place there, until the fix that saves it (or the end of the fixes).
local pinNote, pinLabel
local sampling, count, expiry, started, initial = false, 0, nil, false, false
local reserved = false
local held = nil
local CHAT_OFF = "Chat is off for this phone. Places are not being watched."
local UNPAIRED = "This phone is not paired. Places are not being watched."
local north, east, scale
local function now() return clock.wall_ms() end
local function stamp(at) return os.date("%a %H:%M", math.floor(at/1000)) end
local function key(at) return string.format("%.0f", at) end
local function get(kind, name) return rows[kind] and rows[kind][name] end
local function put(kind, name, at, data)
	local bucket = rows[kind] or {}
	rows[kind] = bucket
	if not bucket[name] or bucket[name].at < at then
		bucket[name] = {at=at, data=data, epoch=epoch}
	end
end
local function save(kind, name, data, at)
	at = at or now()
	if facts.exec([[INSERT INTO practice_observation(kind,name,epoch,at,value) VALUES(?,?,?,?,?)
		ON CONFLICT(kind,name) DO UPDATE SET epoch=excluded.epoch,at=excluded.at,value=excluded.value]],
		{kind,name,epoch,at,encode(data)}) then
		put(kind,name,at,data)
		return true
	end
	problem = "Couldn’t save practice on this phone."
	return false
end

local function coverage(reason)
	save("coverage","last",{reason=reason})
end
local function gap(reason)
	local at = now()
	-- A run of bad fixes is one gap, not a history row per sample.
	local last = get("coverage","last")
	if last and last.data.reason==reason and get("gap",key(last.at)) then return end
	save("gap",key(at),{reason=reason},at)
	save("coverage","last",{reason=reason},at)
end
local function dayKey() return os.date("%Y%m%d", math.floor(clock.wall())) end
local function fineFixes()
	local row = get("day", dayKey())
	return if row then row.data.fixes or 0 else 0
end
-- The owner naming a place is never refused. A circle crossing may use the
-- whole day; a motion wake or a recheck may use ROAMING of it.
local function overBudget()
	if pin or fineFixes() < (if reserved then FINE_BUDGET else ROAMING) then return false end
	problem = if reserved then "Fine sampling is paused until tomorrow."
		else "Motion wakes are paused until tomorrow. Place crossings are still watched."
	gap("budget")
	return true
end
local function metric(field,source)
	local day = dayKey()
	local previous = get("day",day)
	local data = if previous then table.clone(previous.data) else {}
	data[field] = (data[field] or 0)+1
	if source then data[source]=(data[source] or 0)+1 end
	save("day",day,data)
end
local function stop()
	if expiry then host.cancel(expiry) expiry=nil end
	if sampling then host.fix_burst(0) end
	sampling, count, initial, reserved = false, 0, false, false
	for _,r in rules do r.state = nil end
end
local function sample(seconds, crossing)
	if sampling then return end
	reserved = crossing == true
	if overBudget() then reserved = false return end
	problem=nil
	local why = host.fix_burst(seconds)
	if why ~= "" then
		problem, pin = why, nil
		gap("blocked")
	else
		sampling, count = true, 0
		coverage("sampling")
	end
end

-- A removed place stays as a tombstone with no position, so a copy on the
-- service or on another phone cannot bring it back.
local function places()
	local names = {}
	for name,row in rows.place or {} do
		if not row.data.gone then table.insert(names,name) end
	end
	table.sort(names)
	return names
end
-- Where a named place is: degrees north and east and its radius in metres,
-- or nothing when the owner has not named one (nearhome.luau).
function M.place(name)
	local row=get("place",name)
	if not row or row.data.gone or type(row.data.north)~="number" or type(row.data.east)~="number" then return nil end
	return row.data.north/1000,row.data.east/1000,row.data.radius or 200
end
local function point(lat,lon)
	return ((lon-east+180)%360-180)*scale,(lat-north)*METRES
end
local function collect(expr, used, r)
	local op, name = expr[1],expr[2]
	if op=="any" or op=="all" or op=="not" then
		for i=2,#expr do collect(expr[i],used,r) end
	elseif op=="motion" then
		r.needsMotion=true
	elseif op~="time" then
		used[name] = true
		if op=="destination" then r.choice=name end
		if op=="eta" or op=="likely" or op=="enter" or op=="inside" then
			if not r.target or op=="eta" or op=="likely" then r.target=name end
		end
		if op=="dwell" then
			r.dwell=r.dwell or {}
			r.dwell[name]=math.max(r.dwell[name] or 0,expr[3])
		end
	end
end

-- "motion pending" means Play has been asked and has not answered. Rules that
-- do not need motion may sample, and the card still says Starting.
local function armed(r,health)
	return health=="watching" or (health=="regions only" or health=="motion pending") and not r.needsMotion
end
local function answered(r,health)
	return health=="watching" or health=="regions only" and not r.needsMotion
end

local function canSample(health)
	for _,r in rules do
		if r.program and not r.paused and armed(r,health) then return true end
	end
	return false
end

local function configure()
	local keys = {}
	for _,k in {"place","rule","pause","erase"} do
		for name,row in rows[k] or {} do table.insert(keys,k..name..key(row.at)) end
	end
	table.sort(keys)
	local version = table.concat(keys,"/")
	if signature==version then return end
	signature = version
	stop()
	rules, circles = {}, {}
	local catalog, used = {}, {}
	local ordered=places()
	local centres = {}
	for _,name in ordered do
		local p = rows.place[name].data
		local lat,lon = p.north/1000,p.east/1000
		if not next(catalog) then
			north,east,scale = lat,lon,METRES*math.cos(math.rad(lat))
		end
		local x,y = point(lat,lon)
		local shape = {shape={"circle",x,y,p.radius}}
		if p.route then
			shape.route,shape.width = {},p.width
			for _,q in p.route do table.insert(shape.route,{x+q[1],y+q[2]}) end
		end
		catalog[name],centres[name] = shape,{lat=lat,lon=lon,radius=p.radius}
	end
	for name,row in rows.rule or {} do
		local pause = get("pause",name)
		local paused = if pause and pause.at>math.max(row.at,epoch) then pause.data.reason=="paused" else row.at<=epoch
		local program = geo.compile(row.data,catalog)
		local r = {name=name,revision=row.at,program=program,paused=paused}
		rules[name] = r
		if program and not paused then collect(row.data.when,used,r) end
	end
	local function circle(lat,lon,radius)
		for _,c in circles do
			if lat==c.lat and lon==c.lon and radius==c.radius then return end
		end
		table.insert(circles,{lat=lat,lon=lon,radius=radius})
	end
	for _,name in ordered do
		local c=centres[name]
		if not used[name] then continue end
		circle(c.lat,c.lon,c.radius)
		-- An outer circle gives two outside samples before the inner edge.
		circle(c.lat,c.lon,c.radius+2000)
		local route = rows.place[name].data.route
		if route then circle(c.lat+route[1][2]/METRES,(c.lon+route[1][1]/scale+180)%360-180,2500) end
	end
	if #circles>100 then
		circles = {}
		problem = "Too many regions. No rules are watching."
	end
	if #circles>0 or status then
		status = host.region_watch(circles)
		if canSample(status) then initial=true sample(BURST)
		elseif status~="off" and status~="registering" and status~="motion pending" then gap("blocked") end
	end
end

local function retained(kind)
	return kind=="place" or kind=="rule" or kind=="pause" or kind=="erase"
end

local function standDown(why)
	held = why
	stop()
	circles = {}
	signature = nil
	status = host.region_watch({})
	problem = why
end

function M.hold(why)
	if host.region_watch then standDown(why) end
end

function M.release()
	if not held then return end
	held = nil
	if problem == CHAT_OFF or problem == UNPAIRED then problem = nil end
	signature = nil
	M.sync()
end

function M.sync()
	if not host.region_watch or not facts.ready() then return end
	local info = nil
	if type(host.chat_info) == "function" then
		local known, got = pcall(host.chat_info)
		if known and type(got) == "table" then info = got end
	end
	local paired = true
	if type(host.connection) == "function" then
		local known, conn = pcall(host.connection)
		if known and type(conn) == "table" and conn.has_pad_token == false then paired = false end
	end
	if not paired then standDown(UNPAIRED) return end
	if type(info) == "table" and info.refused then standDown(CHAT_OFF) return end
	if held == CHAT_OFF then
		held = nil
		if problem == CHAT_OFF then problem = nil end
	elseif held then
		return
	end
	local ok,remote = pcall(host.chat_query,"SELECT kind,name,epoch,at,value FROM practice_fact",{})
	local localRows = facts.query("SELECT kind,name,epoch,at,value FROM practice_observation",{})
	if not localRows then return end
	local cutoff = now()-WEEK
	local stale = false
	for _,list in {if ok and type(remote)=="table" then remote else {},localRows} do
		for _,row in list do
			if row.kind=="erase" then
				epoch = math.max(epoch,row.at)
				if list==remote then confirmed = math.max(confirmed,row.at) end
			end
		end
	end
	for kind,bucket in rows do
		for name,row in bucket do
			if kind~="place" and kind~="rule" and kind~="erase" and (row.epoch~=epoch or not retained(kind) and row.at<=cutoff) then
				bucket[name]=nil
			end
		end
	end
	for _,list in {if ok and type(remote)=="table" then remote else {},localRows} do
		for _,row in list do
			if row.kind~="place" and row.kind~="rule" and row.kind~="erase" and
				(row.epoch~=epoch or not retained(row.kind) and row.at<=cutoff) then
				if list==localRows then stale=true end
				continue
			end
			local prior=get(row.kind,row.name)
			if prior and prior.at>=row.at then continue end
			local data=json.decode(row.value)
			if data then put(row.kind,row.name,row.at,data) end
		end
	end
	if stale then
		facts.exec([[DELETE FROM practice_observation WHERE kind NOT IN ('place','erase')
			AND (epoch!=? OR (kind!='pause' AND at<=?))]],{epoch,cutoff})
	end
	if not started and next(rows) then
		started=true
		if get("coverage","last") then gap("interrupted") end
	end
	configure()
end

function M.resume()
	if not host.region_watch then return end
	M.sync()
	if #circles>0 then
		local nextStatus=host.region_watch(circles)
		if status~=nextStatus then
			if canSample(nextStatus) then
				initial=true
				sample(BURST)
			elseif nextStatus~="registering" and nextStatus~="motion pending" then
				stop()
				gap("blocked")
			end
		end
		status=nextStatus
	end
end

local function evaluate(r,f,at)
	local saved=get("trip",r.name)
	local trip=if saved then saved.data else {}
	if trip.revision~=r.revision or trip.rest and at-trip.rest>=REST then
		r.state=nil
		if trip.trip then destination=nil f.destination=nil end
		-- A sustained stop at a confirmed place is the next departure's origin.
		local rested=if trip.rest then trip.inside else nil
		trip={origin=rested,inside=rested}
	end
	local ended=get("boundary","latest")
	if ended and trip.trip and ended.at>=trip.trip then
		r.state=nil
		trip={origin=trip.inside,inside=trip.inside}
	end
	local tripID=trip.trip or at
	local id=r.name.."-"..key(tripID)
	local decision=get("decision",id)
	local prior=decision and decision.data
	if not r.state then
		r.state={places={},fired=if prior and prior.fired then 0 else nil}
		for name,inside in trip.origin or {} do
			r.state.places[name]={origin=inside,from=(trip.from or {})[name],stable=(trip.inside or {})[name]}
		end
	end
	local state,result=r.program.step(r.state,f)
	r.state=state
	local summary={rule=r.name,revision=r.revision,trip=tripID,origin={},from={},inside={}}
	if motion=="still" then summary.rest=trip.rest or at end
	for name,p in state.places do
		summary.origin[name],summary.from[name]=p.origin,p.from
		summary.inside[name]=if p.stable~=nil then p.stable else (trip.inside or {})[name]
	end
	if encode(summary)~=encode(trip) then save("trip",r.name,summary) end
	if result.gap or result.reason=="jump" or result.reason=="stale or inaccurate" then gap("interrupted") end
	local target=r.target and state.places[r.target]
	local fired=if prior and prior.fired then prior.fired elseif result.action then at else nil
	local arrival=if prior and prior.arrival then prior.arrival
		elseif target and target.inside and (target.enter or target.origin==false) then at else nil
	local reason=if fired then "matched" elseif arrival then "arrived without a match" else result.reason
	if not prior or prior.reason~=reason or prior.arrival~=arrival or prior.fired~=fired then
		-- Store only truth values. Labels are reconstructed from the rule,
		-- keeping place names out of feedback, metrics and gap rows.
		local evidence={}
		for i,leaf in r.program.explain(state,f) do
			evidence[i]=if leaf.value=="true" then "T" elseif leaf.value=="false" then "F" else "?"
		end
		local truth=if prior and prior.fired then prior.truth else table.concat(evidence)
		save("decision",id,{rule=r.name,revision=r.revision,trip=tripID,reason=reason,fired=fired,arrival=arrival,truth=truth},at)
	end
	local waiting=false
	if not fired then
		for name,duration in r.dwell or {} do
			local p=state.places[name]
			if p and p.inside and f.at-p.since<duration then waiting=true end
		end
	end
	return (fired and (arrival or not target)) or motion=="still" and count>=3 and not waiting, waiting
end

function M.event(e)
	if e.status then
		local active=canSample(status)
		status=e.status
		if canSample(status) then
			if not active and not sampling then initial=true sample(BURST) end
		else
			gap("blocked")
			coverage("blocked")
		end
	elseif e.edge or e.motion then
		if #circles==0 or not canSample(status) then return end
		if e.motion then
			motion=if e.age>=0 and e.age<=120 and e.motion~="" then e.motion else nil
			lastMotion=clock.uptime()-e.age
		end
		initial=false
		metric("wakes",if e.edge then "edges" else "transitions")
		coverage("wake")
		sample(BURST,e.edge~=nil)
	elseif e["end"] then
		if count==0 then gap("no fixes") end
		if pin then problem="No precise fix. Try again outside." end
		if e["end"]~="ended" then problem=e["end"] end
		if pin then
			acknowledge.revise(pinNote,"Couldn’t save "..pinLabel..": "..string.lower(string.sub(problem,1,1))..string.sub(problem,2))
			pinNote=nil
		end
		pin=nil
		stop()
		coverage("ended")
	elseif e.at and sampling then
		count+=1
		metric("fixes")
		if overBudget() then
			stop()
			return
		end
		if pin and e.age>=0 and e.age<=30 and e.acc>0 and e.acc<=50 then
			local name=pin
			pin=nil
			local earlier=get("place",name)
			if save("place",name,{north=math.round(e.lat*1000),east=math.round(e.lon*1000),radius=200},
				math.max(now(),if earlier then earlier.at+1 else 0)) then
				problem=nil
				S.show_toast("Saved a private place.")
				acknowledge.revise(pinNote,"Saved "..pinLabel..".")
				pinNote=nil
			end
			configure()
			return
		end
		if not north then return end
		local at=now()
		local date=os.date("*t",math.floor(at/1000))
		if lastMotion and clock.uptime()-lastMotion>2*60*60 then motion=nil end
		local x,y=point(e.lat,e.lon)
		-- The OS can batch a region alert beyond the useful window.
		-- Keep an existing burst while a circle can be reached within
		-- its budget. Radial progress is never evidence for a rule.
		local near,approaching=false,false
		local previous
		for _,r in rules do
			if r.state and r.state.fix then previous=r.state break end
		end
		for _,c in circles do
			local cx,cy=point(c.lat,c.lon)
			local distance=math.sqrt((x-cx)^2+(y-cy)^2)
			if distance<=c.radius+e.acc then near=true end
			if previous and e.age>=0 and e.age<=30 and e.acc>0 and e.acc<=50 then
				local old=previous.fix
				local seconds=e.at-previous.at
				local progress=math.sqrt((old.x-cx)^2+(old.y-cy)^2)-distance-old.acc-e.acc
				if seconds>0 and seconds<=30 and progress>0 and progress<=70*seconds
					and distance-c.radius<=BURST*progress/seconds then approaching=true end
			end
		end
		if approaching and motion=="still" then motion=nil end
		local f={x=x,y=y,acc=e.acc,at=e.at,age=e.age,motion=motion,destination=destination,
			day=(date.wday+5)%7+1,minute=date.hour*60+date.min}
		local finished,waiting=true,false
		for _,r in rules do
			if r.program and not r.paused and armed(r,status) then
				local done,dwelling=evaluate(r,f,at)
				if not done then finished=false end
				if dwelling then waiting=true end
			end
		end
		if expiry then host.cancel(expiry) end
		expiry=host.after(30,function()
			expiry=nil
			for _,r in rules do r.state=nil end
			if sampling then gap("interrupted") end
		end)
		if (finished or (initial or not near) and count>=3 and not waiting and not approaching) and not pin then
			stop()
			coverage("ended")
		end
	end
end

function M.take(words)
	local text=phrase.command(words)
	if text=="forget trips" then
		M.action("practice.forget")
		if host.region_watch then acknowledge.reply("Forgot your trips.") end
		return true
	end
	if text=="stop practice" then
		M.action("practice.stop")
		if host.region_watch then acknowledge.reply("Stopped practice.") end
		return true
	end
	local name=({["this is home"]="home",["this is my home"]="home",["this is my work parking"]="work_parking"})[text]
		or text:match("^save this place as ([%w _-]+)$")
	if not name then return false end
	name=name:gsub(" +","_")
	local label=name:gsub("_"," ")
	if not host.fix_burst or not facts.ready() or #name>40 or not name:match("^%a") then
		S.show_toast("Use a short place name on your Android phone.",true)
		acknowledge.reply("Couldn’t save that place. Use a short place name on your Android phone.")
		return true
	end
	pin,problem=name,nil
	sample(PIN)
	if pin then
		pinLabel=label
		acknowledge.reply("Saving "..label.."… waiting for a precise fix.")
		acknowledge.wants_id(function(id) pinNote=id end)
	else
		acknowledge.reply("Couldn’t save "..label..": "..string.lower(string.sub(problem or "no location fix",1,1))..string.sub(problem or "no location fix",2))
	end
	return true
end

local page={}
function M.action(id)
	if not id:match("^practice%.") then return false end
	local op,name=id:match("^practice%.(%a+)%.?(.*)$")
	if not host.region_watch then
		S.show_toast("Open practice on your Android phone.",true)
		return true
	end
	if op=="settings" then
		system.open_settings("app")
	elseif op=="forget" then
		local at=math.max(now(),epoch+1)
		for _,r in rules do at=math.max(at,r.revision+1) end
		if save("erase","history",{},at) then
			epoch=at
			if pin then acknowledge.revise(pinNote,"Didn’t save "..pinLabel..": you cleared your trips first.") pinNote=nil end
			pin, destination, motion, lastMotion=nil,nil,nil,nil
			M.sync()
			stop()
			page={}
		end
	elseif op=="drop" then
		local row=get("place",name)
		if row and not row.data.gone and save("place",name,{gone=true},math.max(now(),row.at+1)) then
			problem=nil
			configure()
			S.show_toast("Removed "..name..".")
		end
	elseif op=="end" then
		save("boundary","latest",{})
		destination=nil
		stop()
		S.show_toast("Trip ended.")
	elseif op=="stop" then
		for rule in rules do save("pause",rule,{reason="paused"}) end
		if pin then acknowledge.revise(pinNote,"Didn’t save "..pinLabel..": practice was stopped first.") pinNote=nil end
		pin=nil
		stop()
		configure()
	elseif op=="pause" or op=="resume" then
		save("pause",name,{reason=if op=="pause" then "paused" else "resumed"})
		problem=nil
		configure()
	elseif op=="missed" and rules[name] then
		-- The owner can identify a miss even when the OS never woke us.
		-- Keep it distinct from an observed arrival or a timed prediction.
		local at=now()
		local id=name.."-"..key(at)
		if save("decision",id,{rule=name,revision=rules[name].revision,trip=at,reason="miss reported"},at) then
			save("outcome",id,{rule=name,trip=at,reason="missed"})
			page[name]=1
		end
	elseif op=="right" or op=="wrong" then
		local row=get("decision",name)
		if row then
			save("outcome",name,{rule=row.data.rule,trip=row.data.trip,reason=op})
			if op=="wrong" then
				save("pause",row.data.rule,{reason="paused"})
				configure()
			end
		end
	elseif op=="destination" then
		destination=name
	elseif op=="older" or op=="newer" then
		page[name]=(page[name] or 1)+(if op=="older" then 1 else -1)
	elseif op=="retry" then
		problem=nil
		M.resume()
		if canSample(status) then initial=true sample(BURST) end
	end
	return true
end

local function button(id,title)
	return {type="button",id="practice."..id,title=title,style="bordered",min_height=48}
end

function M.card()
	local saved=places()
	if not next(rules) and not pin and not problem and #saved==0 and epoch<=confirmed then return nil end
	local children={}
	local function label(text,font)
		table.insert(children,{type="text",text=text,font=font or "body",wrap=true})
	end
	if pin then label("Waiting for a precise fix…") end
	if epoch>confirmed then label("Cleared here. Waiting for the service to clear history.") end
	if problem then label(problem) end
	if not next(rules) and #saved>0 then
		label("Saved places · "..table.concat(saved,", "))
		label("Ask for a practice rule to start watching.")
	end
	if status and status~="watching" and status~="registering" and status~="motion pending" and status~="off" or problem then
		if status and status~="off" then
			local words = if status=="regions only" then "Motion unavailable. Check access or end each trip manually."
				elseif status=="location_accuracy" then "Turn on location accuracy. In system settings, turn on Google Location Accuracy."
				else status
			label(words)
		end
		table.insert(children,decide.row({button("settings","Open settings"),button("retry","Retry")}))
	end
	local last=get("coverage","last")
	if last and #circles>0 then
		label((if sampling then "Sampling" else "Last check").." · "..stamp(last.at),"caption")
	end
	local recent
	for _,row in rows.gap or {} do if not recent or row.at>recent.at then recent=row end end
	if recent then
		label("Coverage unknown · "..stamp(recent.at).." · "..recent.data.reason,"caption")
	end
	local names={}
	for name in rules do table.insert(names,name) end
	table.sort(names)
	local quiet=false
	for _,name in names do
		local r=rules[name]
		local state=if not r.program then "Check definition" elseif r.paused then "Paused"
			elseif answered(r,status) then "Watching" elseif status=="registering" or status=="motion pending" then "Starting…" else "Not watching"
		if state=="Watching" or state=="Starting…" then quiet=true end
		local verb=if r.program and r.program.action=="signal" then "messaged" else "checked the booking"
		label(name.." · "..state,"headline")
		if r.program then label((if r.program.action=="signal" then "Message" else "Check booking").." when "..r.program.words,"subheadline") end
		local past={}
		for id,row in rows.decision or {} do
			if row.data.rule==name and row.data.revision==r.revision then table.insert(past,{id=id,at=row.at,data=row.data}) end
		end
		table.sort(past,function(a,b) return a.at>b.at end)
		local index=math.clamp(page[name] or 1,1,math.max(1,#past))
		local row=past[index]
		if row then
			local d=row.data
			local words=if d.fired then "Would have "..verb.." at "..stamp(d.fired) else "No action · "..stamp(row.at).." · "..d.reason
			if d.reason=="miss reported" then words="You reported a missed trip · "..stamp(row.at) end
			if d.arrival then words..=" · arrived "..stamp(d.arrival) end
			label(words)
			local details={}
			for i=1,#(d.truth or "") do
				local value=d.truth:sub(i,i)
				local condition=r.program and r.program.conditions[i]
				if condition and value~="T" then
					table.insert(details,(if value=="F" then "False" else "Unknown").." · "..condition)
				end
			end
			if #details>0 then label(table.concat(details,"\n"),"caption") end
			local outcome=get("outcome",row.id)
			if d.reason~="miss reported" then
				if outcome then label("You marked this "..outcome.data.reason..".","caption") end
				table.insert(children,decide.row({button("right."..row.id,"That was right"),button("wrong."..row.id,"That was wrong")}))
			end
			if #past>1 then
				local nav={}
				if index>1 then table.insert(nav,button("newer."..name,"Newer")) end
				if index<#past then table.insert(nav,button("older."..name,"Older")) end
				table.insert(children,decide.row(nav))
			end
		else label("No decision recorded. That is not a result that nothing happened.","caption") end
		local actions={if r.paused then button("resume."..name,"Resume") else button("pause."..name,"Pause")}
		if not r.paused then table.insert(actions,button("missed."..name,"Report a missed trip")) end
		if r.choice and not r.paused then table.insert(actions,button("destination."..r.choice,"Going to "..r.choice)) end
		table.insert(children,decide.row(actions))
	end
	if #saved>0 then
		label("Places on this phone and the service","caption")
		for _,name in saved do
			table.insert(children,decide.row({button("drop."..name,"Remove "..name)}))
		end
	end
	if quiet then label("A quiet interval is unknown coverage, not a result that nothing happened.","caption") end
	if next(rules) then
		label("Practice only. Nothing sent or booked. History lasts seven days.","caption")
		table.insert(children,decide.row({button("end","End trip"),button("forget","Forget trips and pause")}))
	end
	return {type="vstack",spacing=8,padding={8,12},children=children}
end
return M
