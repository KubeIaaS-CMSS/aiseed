export interface ContainerResources {
  cpu_millis: number;
  memory_bytes: number;
  cpu_source: string;
  memory_source: string;
}
export interface ContainerResourcesRequest { cpu_millis: number; memory_bytes: number }
