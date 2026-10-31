import { Cloud, HardDrives, Laptop } from "@phosphor-icons/react";
import type { Host } from "./api.ts";

export const HOSTS: { id: Host; name: string; root: string }[] = [
  { id: "ec2", name: "EC2", root: "/home/ubuntu/projects/…" },
  { id: "cloud", name: "Cloud", root: "/home/cloud/projects/…" },
  { id: "mac", name: "Mac", root: "~/projects/…" },
];

export const hostName = (h: Host | null) => HOSTS.find((x) => x.id === (h ?? "ec2"))!.name;

export function HostIcon({ host, size }: { host: Host | null; size: number }) {
  if (host === "mac") return <Laptop size={size} />;
  if (host === "cloud") return <Cloud size={size} />;
  return <HardDrives size={size} />;
}
