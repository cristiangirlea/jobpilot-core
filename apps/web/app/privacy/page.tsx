"use client";

import Link from "next/link";
import {useEffect,useState} from "react";
import {api,token} from "@/lib/api";
import {ErrorMessage,Header} from "@/components/UI";
import type {PrivacyInfo} from "@/lib/types";

// This page is open to everyone, signed in or not, so it does not use the
// Shell, which sends a visitor without a session to the login page.
export default function Privacy(){
  const [info,setInfo]=useState<PrivacyInfo|null>(null);
  const [error,setError]=useState("");
  const [signedIn,setSignedIn]=useState(false);
  useEffect(()=>{
    setSignedIn(!!token());
    api<PrivacyInfo>("/privacy").then(x=>{
      // Half a policy would read as "nothing is stored".
      if(!x?.stored?.length||!Array.isArray(x.recipients)||!Array.isArray(x.other_recipients))throw new Error("The server's answer is incomplete.");
      setInfo(x);
    }).catch(e=>setError(`Could not read this server's privacy information. Reload the page to try again. (${(e as Error).message})`));
  },[]);
  return <main className="mx-auto min-h-screen max-w-3xl px-5 py-10 [overflow-wrap:anywhere] sm:px-8">
    <p className="mb-8 text-sm"><Link className="font-semibold text-moss" href={signedIn?"/settings":"/login"}>{signedIn?"Back to Settings":"Back to sign in"}</Link></p>
    <Header eyebrow="JobPilot Core" title="Privacy" description="What this server stores about you, why, who receives it, and what you can do about it."/>
    <ErrorMessage message={error}/>
    {!info&&!error&&<p className="muted">Loading…</p>}
    {info&&<Policy info={info} signedIn={signedIn}/>}
  </main>;
}

function Section({title,children}:{title:string;children:React.ReactNode}){
  return <section className="card mb-5"><h2 className="font-semibold">{title}</h2><div className="mt-3 space-y-3 text-sm leading-relaxed text-ink/80">{children}</div></section>;
}

// Given shows what the operator set, as text, or says that it is missing.
function Given({value,missing}:{value:string;missing:string}){
  return value?<p className="whitespace-pre-line">{value}</p>:<p className="text-amber-800">{missing}</p>;
}

// Contact becomes a link only when it is nothing but an address: anything else
// the operator wrote stays text.
function Contact({value}:{value:string}){
  const href=/^[\w.+-]+@[\w-]+(\.[\w-]+)+$/.test(value)?`mailto:${value}`:/^https:\/\/[^\s/]+\S*$/i.test(value)?value:"";
  return href?<a className="font-semibold text-moss underline" href={href}>{value}</a>:<>{value}</>;
}

function Policy({info,signedIn}:{info:PrivacyInfo;signedIn:boolean}){
  const contact=info.contact?<Contact value={info.contact}/>:null;
  return <>
    <Section title="Who runs this server">
      <Given value={info.operator} missing="The operator of this server has not given a name here."/>
      {contact?<p>Contact, for any question or request about your data: {contact}</p>:<p className="text-amber-800">The operator of this server has not given a contact address here.</p>}
      <p>JobPilot is software that anyone can run. Whoever runs this server decides what happens to the data on it, and is responsible for it.</p>
    </Section>
    <Section title="What is stored, and why">
      <p>All of it is stored to provide the service you signed up for: finding jobs that fit you, preparing applications, and keeping track of them. JobPilot uses it for nothing else.</p>
      <ul className="list-disc space-y-2 pl-5">{info.stored.map(x=><li key={x.key}>{x.description}</li>)}</ul>
      <p>All of that is in the server&apos;s database. To limit sign-in and sign-up attempts, it also keeps the network address they come from, and a hash of the email address, in its memory. These never go into the database, and are gone at the latest when the server restarts.</p>
      <p>The server&apos;s log holds technical messages. They can name an email address that an email could not be sent to, and the internal ids of accounts, applications, jobs, answers and agent tokens.</p>
      <p>Your browser keeps your sign-in token until you sign out. There are no tracking cookies.</p>
    </Section>
    <Section title="Please leave this out">
      <p>Do not put special-category data in your CV, your profile or your answers: nothing about your health, religion, politics, ethnic origin, union membership or sexual orientation. Leave out photos and your birth date too. JobPilot does not need any of it.</p>
    </Section>
    <Section title="Who receives your data">
      <p><strong>No application is sent to an employer unless you approve it.</strong></p>
      <ul className="list-disc space-y-2 pl-5">{info.recipients.map(x=><li key={x.name}><strong>{x.name}.</strong> {x.receives}</li>)}{info.other_recipients.map((x,i)=><li key={`other-${i}`}><strong>{x}</strong> (named by the operator)</li>)}</ul>
      {!info.other_recipients.length&&<p className="text-amber-800">The operator of this server has not named any others, such as the company that hosts it.</p>}
      <p>An assistant or script that you connect with an agent token reads what that token allows, and passes it to whoever provides it.</p>
    </Section>
    <Section title="How long it is kept">
      <Given value={info.retention} missing="The operator of this server has not said how long data is kept, or what happens to accounts nobody uses."/>
      <p>When you delete your account, everything stored for it is gone from the database at once. Job postings that all accounts share, or that another account uses too, stay, and are no longer linked to your account. One you pasted in keeps the text and link you gave it, so leave personal details out of what you paste. Whoever invited you still sees that the invite was used.</p>
      <p>Deleting a single thing can leave copies in what was made from it:</p>
      <ul className="list-disc space-y-2 pl-5">
        <li>An answer stays in the applications already prepared with it, and in the notification that asked you to approve it.</li>
        <li>What was read from a CV stays in the corrections proposed for your profile, in the CVs tailored from it, and in your profile if you imported it. Its name stays in notifications, and an application it was sent with keeps the file&apos;s name and fingerprint.</li>
      </ul>
      <p>Those copies go when you delete your account. No deletion reaches the server&apos;s log, or what an employer or an AI provider already received. Copies can also stay in backups:</p>
      <Given value={info.backups} missing="The operator of this server has not said how long deleted data stays in backups."/>
    </Section>
    <Section title="Your rights">
      <ul className="list-disc space-y-2 pl-5">
        <li><strong>See it and take it with you.</strong> Settings, Your data: Download my data gives you everything in the list under &ldquo;What is stored, and why&rdquo; as one file. What the server&apos;s memory and log hold is not in it.</li>
        <li><strong>Correct it.</strong> Change your profile, CVs, answers and filters on their own pages.</li>
        <li><strong>Delete it.</strong> Settings, Your data: Delete my account removes your account and everything stored for it from the database. What was already sent to an employer stays with that employer.</li>
        <li><strong>Ask or object.</strong> {contact?<>For anything you cannot do yourself, contact the operator: {contact}</>:"For anything you cannot do yourself, ask the operator of this server."} You can also complain to your data protection authority.</li>
      </ul>
      {signedIn&&<p><Link className="font-semibold text-moss" href="/settings">Open Settings</Link></p>}
    </Section>
    <Section title="What protects it">
      <ul className="list-disc space-y-2 pl-5">
        <li>Only this page, the sign-in pages and the server&apos;s health status need no account. Everything else needs a signed-in account or an agent token you created, and shows that account&apos;s own data and the jobs all accounts share.</li>
        <li>Passwords and emailed links are stored only as hashes, so they cannot be read back. Of an agent token or an invite code, a hash and the first characters are stored.</li>
        <li>Sign-in attempts are limited. A password reset signs every browser out. An agent token can be revoked at any time. Its record, without the token itself, stays until the account is deleted.</li>
        <li>JobPilot does not encrypt its database itself. Whoever runs this server can reach what is stored on it.</li>
      </ul>
      <p>JobPilot does not detect a breach or announce one by itself: that is up to the operator. Where the GDPR applies, the operator must report a breach that puts people at risk to the data protection authority within 72 hours of learning of it, and must tell you without undue delay when the risk to you is high.</p>
    </Section>
    <Section title="Minimum age">
      <Given value={info.minimum_age} missing="The operator of this server has not given a minimum age for signing up."/>
    </Section>
  </>;
}
